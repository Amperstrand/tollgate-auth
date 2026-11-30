package cashu

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// cdkPath returns the cdk-cli binary to invoke. It is configurable because the
// binary is frequently NOT in /usr/local/bin (distro packages, per-arch
// downloads, container images), and a hardcoded absolute path turned a
// configuration problem into an opaque redemption failure.
func cdkPath() string {
	if p := strings.TrimSpace(os.Getenv("TOLLGATE_CDK_CLI")); p != "" {
		return p
	}
	return "/usr/local/bin/cdk-cli"
}

// ReconcileError reports a redemption whose ledger side-effect could NOT be
// confirmed. Funds MAY have moved: the cdk-cli swap can complete and the
// process die before printing a receipt. Callers must not treat this as a
// plain failure — a bare retry is refused by the mint as a replay, so the
// operator has to reconcile against the wallet database by hand.
type ReconcileError struct {
	TokenPrefix string // first chars of the token, for correlation. Never the whole token.
	Reason      string
	Output      string
	Err         error
}

func (e *ReconcileError) Error() string {
	return fmt.Sprintf("cdk-cli redemption UNCONFIRMED (funds may have moved — reconcile before retrying): %s", e.Reason)
}

func (e *ReconcileError) Unwrap() error { return e.Err }

// AmountMismatchError reports a receipt that contradicts the expected token
// worth. Funds did move, but the grant cannot be priced safely, so this is a
// definitive failure rather than an unconfirmed redemption: cdk reported a
// different number than the token is worth, which means the price table or the
// token was wrong.
type AmountMismatchError struct {
	Minted int64
	Worth  int64
}

func (e *AmountMismatchError) Error() string {
	return fmt.Sprintf("cdk-cli amount disagreement: minted %d, token worth %d", e.Minted, e.Worth)
}

// AsReconcile reports whether err is (or wraps) a *ReconcileError.
func AsReconcile(err error, target **ReconcileError) bool {
	return errors.As(err, target)
}

// tokenPrefix keeps just enough of a token to correlate a reconciliation
// without writing a spendable secret into a log line.
func tokenPrefix(token string) string {
	if len(token) <= 12 {
		return token[:min(len(token), 4)] + "…"
	}
	return token[:12] + "…"
}

// receipt patterns for cdk-cli output. The amount is captured so it can be
// checked against the expected worth of the token.
var (
	reCompensated = regexp.MustCompile(`(\d+)\s+compensated`)
	reSkipped     = regexp.MustCompile(`(\d+)\s+skipped`)
	reFailed      = regexp.MustCompile(`(\d+)\s+failed`)
	reReceived    = regexp.MustCompile(`Received:\s*(\d+)`)
)

// RedeemToken calls cdk-cli to redeem a token into the wallet, using the
// configured binary path and the strict receipt checks.
//
// It returns the amount (in the token's unit) that cdk-cli reported as
// received, so callers can price the grant from the actual receipt rather than
// from a re-decode of the token.
func RedeemToken(tokenStr string, walletDir string) (int64, error) {
	return RedeemTokenWith(tokenStr, walletDir, cdkPath(), 0)
}

// RedeemTokenWith is the testable core. expectedAmount, when non-zero, must
// agree with the amount cdk-cli reports as received.
//
// cdk-cli v0.16.0's exit codes are NOT a reliable success signal:
//   - full-DLEQ receive prints "Recovered 0 operations, N compensated, …" and
//     exits 1 (it emits "Error: code: 14005" after succeeding);
//   - no-DLEQ receive prints "Received: N" and exits 0.
//
// So success is decided by a receipt line carrying an amount, never by the exit
// code alone. If the process fails without a receipt, the outcome is
// UNCONFIRMED, not failed — the swap may already have landed.
func RedeemTokenWith(tokenStr, walletDir, cdkBin string, expectedAmount int64) (int64, error) {
	// Defense-in-depth: validate token before passing to subprocess.
	if len(tokenStr) > 4096 {
		return 0, fmt.Errorf("token too long (%d bytes)", len(tokenStr))
	}
	if !strings.HasPrefix(tokenStr, "cashuA") && !strings.HasPrefix(tokenStr, "cashuB") {
		return 0, fmt.Errorf("invalid token prefix")
	}
	if cdkBin == "" {
		cdkBin = cdkPath()
	}
	if _, err := os.Stat(cdkBin); err != nil {
		return 0, fmt.Errorf("cdk-cli not found at %q (set TOLLGATE_CDK_CLI to its real path): %w", cdkBin, err)
	}

	cmd := exec.Command(cdkBin,
		"--work-dir", walletDir,
		"receive",
		"--allow-untrusted",
		tokenStr,
	)
	out, runErr := cmd.CombinedOutput()
	output := string(out)

	amount, err := parseReceipt(output, expectedAmount)
	if err == nil {
		log.Printf("cdk-cli receive: confirmed %d (exit=%v)", amount, runErr)
		return amount, nil
	}

	// No usable receipt. Distinguish "nothing moved" from "we cannot tell".
	var am *AmountMismatchError
	if errors.As(err, &am) {
		// A receipt was printed but it contradicts the expected worth: fail
		// definitively, do not dress it up as an unconfirmed redemption.
		return 0, err
	}
	if isCleanRefusal(err) {
		// The mint explicitly refused (spent/replayed): no funds moved.
		return 0, err
	}
	if runErr == nil {
		// Exited 0 but printed no receipt — we still cannot confirm the swap.
		return 0, &ReconcileError{
			TokenPrefix: tokenPrefix(tokenStr),
			Reason:      "cdk-cli exited 0 without printing a receipt",
			Output:      strings.TrimSpace(output),
		}
	}
	return 0, &ReconcileError{
		TokenPrefix: tokenPrefix(tokenStr),
		Reason:      fmt.Sprintf("cdk-cli failed (%v) without a receipt line", runErr),
		Output:      strings.TrimSpace(output),
		Err:         runErr,
	}
}

// parseReceipt extracts the amount from a cdk-cli success line and verifies it
// against expectedAmount (when non-zero).
func parseReceipt(output string, expectedAmount int64) (int64, error) {
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)

		if m := reCompensated.FindStringSubmatch(trimmed); m != nil {
			compensated, _ := strconv.ParseInt(m[1], 10, 64)
			skipped := subInt(reSkipped, trimmed)
			failed := subInt(reFailed, trimmed)
			if compensated > 0 {
				return checkAmount(compensated, expectedAmount)
			}
			if skipped > 0 {
				return 0, fmt.Errorf("cdk-cli receive: token already spent (skipped %d)", skipped)
			}
			if failed > 0 {
				return 0, fmt.Errorf("cdk-cli receive: token redemption failed (%d failed)", failed)
			}
			continue
		}

		if m := reReceived.FindStringSubmatch(trimmed); m != nil {
			received, _ := strconv.ParseInt(m[1], 10, 64)
			if received > 0 {
				return checkAmount(received, expectedAmount)
			}
		}
	}
	return 0, fmt.Errorf("no receipt in cdk-cli output: %s", strings.TrimSpace(output))
}

func subInt(re *regexp.Regexp, s string) int64 {
	if m := re.FindStringSubmatch(s); m != nil {
		v, _ := strconv.ParseInt(m[1], 10, 64)
		return v
	}
	return 0
}

func checkAmount(got, want int64) (int64, error) {
	if want != 0 && got != want {
		return 0, &AmountMismatchError{Minted: got, Worth: want}
	}
	return got, nil
}

// isCleanRefusal reports whether err describes a mint refusal where provably no
// funds moved (so a ReconcileError would be misleading).
func isCleanRefusal(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "already spent") || strings.Contains(s, "redemption failed")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
