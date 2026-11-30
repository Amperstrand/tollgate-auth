package cashu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests drive RedeemToken through a FAKE cdk-cli so the real parsing and
// error handling is exercised, not a re-implementation of it. The fake models
// cdk-cli v0.16.0's actual, observed behaviours — including exiting 1 on a
// successful full-DLEQ receive, which is why "exit code == 0" must never be the
// success test.

// writeFakeCDK drops an executable shell script that emulates cdk-cli.
func writeFakeCDK(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, "cdk-cli")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("writing fake cdk-cli: %v", err)
	}
	return path
}

func TestRedeem_SuccessNoDLEQ_ReceivedAndExitZero(t *testing.T) {
	dir := t.TempDir()
	writeFakeCDK(t, dir, `echo "Received: 8"`)
	t.Setenv("TOLLGATE_CDK_CLI", filepath.Join(dir, "cdk-cli"))
	if err := RedeemToken("cashuBtoken", t.TempDir()); err != nil {
		t.Fatalf("expected success for a plain Received: 8, got %v", err)
	}
}

func TestRedeem_SuccessFullDLEQ_ExitsOneButCompensates(t *testing.T) {
	// cdk-cli v0.16.0 exits 1 AFTER a successful full-DLEQ receive.
	dir := t.TempDir()
	writeFakeCDK(t, dir, `echo "Recovered 0 operations, 8 compensated, 0 skipped, 0 failed"
echo "Error: code: 14005"
exit 1`)
	t.Setenv("TOLLGATE_CDK_CLI", filepath.Join(dir, "cdk-cli"))
	if err := RedeemToken("cashuBtoken", t.TempDir()); err != nil {
		t.Fatalf("compensated>0 with exit 1 is still a successful redemption, got %v", err)
	}
}

// The dangerous one: the swap completed but the process died before printing
// anything. Reporting success here would lose the customer's money silently.
func TestRedeem_SilentAfterSwap_MustNotSucceed(t *testing.T) {
	dir := t.TempDir()
	writeFakeCDK(t, dir, `exit 0`) // no output at all
	t.Setenv("TOLLGATE_CDK_CLI", filepath.Join(dir, "cdk-cli"))
	if err := RedeemToken("cashuBtoken", t.TempDir()); err == nil {
		t.Fatal("silent cdk-cli must NOT be reported as success — the customer cannot retry spent proofs")
	}
}

func TestRedeem_AlreadySpent_IsRejected(t *testing.T) {
	dir := t.TempDir()
	writeFakeCDK(t, dir, `echo "Recovered 0 operations, 0 compensated, 8 skipped, 0 failed"`)
	t.Setenv("TOLLGATE_CDK_CLI", filepath.Join(dir, "cdk-cli"))
	err := RedeemToken("cashuBtoken", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "spent") {
		t.Fatalf("already-spent must be rejected, got %v", err)
	}
}

func TestRedeem_ReceivedZero_IsNotSuccess(t *testing.T) {
	dir := t.TempDir()
	writeFakeCDK(t, dir, `echo "Received: 0"`)
	t.Setenv("TOLLGATE_CDK_CLI", filepath.Join(dir, "cdk-cli"))
	if err := RedeemToken("cashuBtoken", t.TempDir()); err == nil {
		t.Fatal("Received: 0 means nothing was redeemed")
	}
}

func TestRedeem_GarbageOutput_DoesNotSucceed(t *testing.T) {
	dir := t.TempDir()
	writeFakeCDK(t, dir, `echo "bash: some totally unrelated error"`)
	t.Setenv("TOLLGATE_CDK_CLI", filepath.Join(dir, "cdk-cli"))
	if err := RedeemToken("cashuBtoken", t.TempDir()); err == nil {
		t.Fatal("unrecognised output must fail closed")
	}
}

func TestRedeem_BinaryMissing_ReportsError(t *testing.T) {
	t.Setenv("TOLLGATE_CDK_CLI", "/nonexistent/cdk-cli")
	if err := RedeemToken("cashuBtoken", t.TempDir()); err == nil {
		t.Fatal("a missing cdk-cli binary must surface an error")
	}
}

// The env override must actually be honoured, otherwise every test above is
// vacuous. This test asserts the binary we configured is the one invoked.
func TestRedeem_HonoursConfiguredBinaryPath(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "called")
	writeFakeCDK(t, dir, `touch "`+marker+`"
echo "Received: 8"`)
	t.Setenv("TOLLGATE_CDK_CLI", filepath.Join(dir, "cdk-cli"))
	if err := RedeemToken("cashuBtoken", t.TempDir()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("TOLLGATE_CDK_CLI was not honoured — the configured binary was never executed")
	}
}
