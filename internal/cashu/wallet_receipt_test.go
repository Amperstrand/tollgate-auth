package cashu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeCdk writes a shell script that models cdk-cli v0.16.0's real behaviours and
// returns its path. Each case corresponds to a behaviour observed in the wild:
//
//   - "ok_no_dleq":  prints "Received: N" and exits 0
//   - "ok_dleq":     prints "Recovered 0 operations, N compensated, ..." and exits 1
//   - "silent_swap": performs the swap then dies before printing anything (exit 1)
//   - "spent":       prints a skipped/recovery line and exits 1
//   - "garbage":     prints unrelated text and exits 0
func fakeCdk(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "cdk-cli")
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake cdk: %v", err)
	}
	return p
}

const testToken = "cashuB" + "notarealtokenjustfortests"

// The amount the fixture token is worth; callers must pass the expected amount.
const testAmount = 8

// --- RED: the silent-after-swap hole ---------------------------------------
//
// cdk-cli can complete the swap into its own database and then die before
// printing anything. The money has moved and the proofs are spent, so a retry
// is refused as replay. The old code discarded the exit code and reported
// failure by scraping stdout, so this case surfaced as "no compensation
// reported" with no signal that funds had actually moved.
//
// The fix must (a) never report success when the ledger side-effect cannot be
// confirmed by an amount-bearing line, and (b) report a DISTINCT,
// reconcilable error so a human/operator can recover the funds rather than
// treating it as a plain failure.
func TestRedeemToken_SilentAfterSwapIsNotSuccess(t *testing.T) {
	cdk := fakeCdk(t, `exit 1`)
	_, err := RedeemTokenWith(testToken, t.TempDir(), cdk, testAmount)
	if err == nil {
		t.Fatal("silent cdk must not be reported as success — funds would be lost with no record")
	}
	var rec *ReconcileError
	if !AsReconcile(err, &rec) {
		t.Fatalf("silent-after-swap must be a ReconcileError (funds may have moved), got %v", err)
	}
}

// A success-exit-1 full-DLEQ receive must still be accepted, and the amount must
// agree with what the token is worth.
func TestRedeemToken_FullDleqSuccessExitOne(t *testing.T) {
	cdk := fakeCdk(t, `echo "Recovered 0 operations, 8 compensated, 0 skipped, 0 failed"; echo "Error: code: 14005"; exit 1`)
	got, err := RedeemTokenWith(testToken, t.TempDir(), cdk, testAmount)
	if err != nil {
		t.Fatalf("full-DLEQ success (exit 1) must be accepted: %v", err)
	}
	if got != testAmount {
		t.Fatalf("amount mismatch: got %d want %d", got, testAmount)
	}
}

// No-DLEQ receive: "Received: N", exit 0.
func TestRedeemToken_NoDleqSuccess(t *testing.T) {
	cdk := fakeCdk(t, `echo "Received: 8"; exit 0`)
	got, err := RedeemTokenWith(testToken, t.TempDir(), cdk, testAmount)
	if err != nil {
		t.Fatalf("no-DLEQ success must be accepted: %v", err)
	}
	if got != testAmount {
		t.Fatalf("amount mismatch: got %d want %d", got, testAmount)
	}
}

// An amount that disagrees with the expected token amount must fail loudly:
// cdk reporting a different number means we mispriced the grant or the token
// was altered.
func TestRedeemToken_AmountDisagreementFails(t *testing.T) {
	cdk := fakeCdk(t, `echo "Received: 5"; exit 0`)
	_, err := RedeemTokenWith(testToken, t.TempDir(), cdk, testAmount)
	if err == nil {
		t.Fatal("amount disagreement must fail")
	}
	if !strings.Contains(err.Error(), "amount") {
		t.Fatalf("error should mention the amount disagreement: %v", err)
	}
}

// Exit 0 with no amount-bearing line is not success either.
func TestRedeemToken_GarbageStdoutIsNotSuccess(t *testing.T) {
	cdk := fakeCdk(t, `echo "hello world"; exit 0`)
	if _, err := RedeemTokenWith(testToken, t.TempDir(), cdk, testAmount); err == nil {
		t.Fatal("exit 0 with no receipt line must not be success")
	}
}

// A spent token is a plain (non-reconcilable) failure: nothing moved.
func TestRedeemToken_SpentTokenIsNotReconcile(t *testing.T) {
	cdk := fakeCdk(t, `echo "Recovered 8 operations, 0 compensated, 8 skipped, 0 failed"; exit 1`)
	_, err := RedeemTokenWith(testToken, t.TempDir(), cdk, testAmount)
	if err == nil {
		t.Fatal("spent token must fail")
	}
	var rec *ReconcileError
	if AsReconcile(err, &rec) {
		t.Fatalf("a cleanly skipped (spent) token did not move funds; must not be reconcilable: %v", err)
	}
}

// --- cdk-cli path must be configurable, not hardcoded ----------------------

func TestCdkPathFromEnv(t *testing.T) {
	want := "/opt/elsewhere/cdk-cli"
	t.Setenv("TOLLGATE_CDK_CLI", want)
	if got := cdkPath(); got != want {
		t.Fatalf("cdkPath() = %q, want env override %q", got, want)
	}
}

func TestCdkPathDefault(t *testing.T) {
	t.Setenv("TOLLGATE_CDK_CLI", "")
	if got := cdkPath(); got != "/usr/local/bin/cdk-cli" {
		t.Fatalf("cdkPath() default = %q, want /usr/local/bin/cdk-cli", got)
	}
}

// A missing binary must be a clear operator error, not a silent failure.
func TestRedeemToken_MissingBinaryIsClear(t *testing.T) {
	_, err := RedeemTokenWith(testToken, t.TempDir(), "/nonexistent/cdk-cli-not-here", testAmount)
	if err == nil {
		t.Fatal("missing cdk-cli must fail")
	}
	if !strings.Contains(err.Error(), "cdk-cli") {
		t.Fatalf("error should name cdk-cli: %v", err)
	}
}
