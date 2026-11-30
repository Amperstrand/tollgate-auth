package cashu

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
)

// cdkCLI resolves the cdk-cli binary to invoke. The path is configurable so
// operators can keep cdk-cli wherever their package manager puts it, and so
// tests can point at a fixture that models cdk-cli's real output contract.
// TOLLGATE_CDK_CLI wins; otherwise fall back to the historical default.
func cdkCLI() string {
	if p := strings.TrimSpace(os.Getenv("TOLLGATE_CDK_CLI")); p != "" {
		return p
	}
	return "/usr/local/bin/cdk-cli"
}

// RedeemToken calls cdk-cli to redeem a token into the wallet.
//
// cdk-cli v0.16.0 output varies by token type:
//   - Full DLEQ tokens: "Recovered 0 operations, N compensated, ..." then exits code 1
//     (bug: prints "Error: code: 14005" after success)
//   - No-DLEQ tokens: "Received: N" then exits code 0
//
// Success is therefore decided from the OUTPUT CONTRACT, never from the exit
// code alone: an explicit non-zero "Received:" amount, or a non-zero
// "compensated" count. The subprocess error is deliberately captured rather
// than discarded, because a binary that cannot be executed at all, or one that
// produces no recognisable output, must fail CLOSED. The customer cannot retry
// spent proofs, so an ambiguous answer must never be reported as success.
func RedeemToken(tokenStr string, walletDir string) error {
	// Defense-in-depth: validate token before passing to subprocess
	if len(tokenStr) > 4096 {
		return fmt.Errorf("token too long (%d bytes)", len(tokenStr))
	}
	if !strings.HasPrefix(tokenStr, "cashuA") && !strings.HasPrefix(tokenStr, "cashuB") {
		return fmt.Errorf("invalid token prefix")
	}

	cmd := exec.Command(
		cdkCLI(),
		"--work-dir", walletDir,
		"receive",
		"--allow-untrusted",
		tokenStr,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		// An exit-1 with a compensation line is still a success (see above), so
		// this is logged, not returned. An execution failure carries no output we
		// could ever validate, so it fails closed below.
		log.Printf("cdk-cli receive: subprocess returned %v (evaluating output contract)", err)
	}
	output := string(out)

	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(line, "compensated") {
			// The "Recovered ... N compensated, M skipped, K failed" summary
			// carries all three counters on ONE line, so it must be parsed as a
			// whole. Skipping it early (as a mere header) loses both the success
			// and the already-spent cases.
			var compensated, skipped, failed int
			fmt.Sscanf(line, "Recovered %d operations, %d compensated, %d skipped, %d failed", new(int), &compensated, &skipped, &failed)
			if compensated > 0 {
				log.Printf("cdk-cli receive: %s", trimmed)
				return nil
			}
			if skipped > 0 {
				return fmt.Errorf("cdk-cli receive: token already spent (skipped)")
			}
			if failed > 0 {
				return fmt.Errorf("cdk-cli receive: token redemption failed")
			}
		}
		if strings.HasPrefix(trimmed, "Received:") {
			var received int
			fmt.Sscanf(trimmed, "Received: %d", &received)
			if received > 0 {
				log.Printf("cdk-cli receive: %s", trimmed)
				return nil
			}
		}
	}
	return fmt.Errorf("cdk-cli receive failed: no compensation reported: %s", strings.TrimSpace(output))
}

// StoreInWallet appends the token to the wallet JSONL file.
func StoreInWallet(tokenStr string, tokenData *TokenData, walletFile string) {
	entry := map[string]interface{}{
		"ts":     tokenData.Mint, // placeholder, caller should set ts
		"mint":   tokenData.Mint,
		"amount": tokenData.Amount,
		"unit":   tokenData.Unit,
		"token":  tokenStr,
	}
	f, err := os.OpenFile(walletFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	line, _ := json.Marshal(entry)
	f.WriteString(string(line) + "\n")
	log.Printf("Wallet +%d %s from %s", tokenData.Amount, tokenData.Unit, tokenData.Mint)
}
