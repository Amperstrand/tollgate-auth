package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `tollgate-auth doctor` answers one question for a non-expert: "is my install
// actually able to authenticate a guest right now?" Today the operator finds out
// by trying RADIUS and reading a log. The failure modes are all silent-ish:
//
//   - secrets.infested.env: the file is there, the mint URL is empty, so every
//     token is rejected as untrusted rather than as misconfigured
//   - wallet dir exists but is root-owned, so cdk-cli fails at first redeem,
//     i.e. after a customer has already paid
//   - clients.conf has the placeholder secret, so the NAS authenticates with
//     "tollgate" and anyone who read the repo can do the same
//   - cdk-cli missing entirely: the binary starts, health looks fine, and the
//     first redemption is the discovery mechanism
//
// Every one of those is checkable in a second without touching the network.
// The exit code matters: 0 = safe to serve, non-zero = do not point an AP here.
func writeDoctorFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	// A healthy install has a wallet dir; create it so each test isolates the
	// single fault it is actually aiming at.
	if err := os.MkdirAll(filepath.Join(dir, "wallet"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func healthyEnv(dir string) map[string]string {
	return map[string]string{
		"secrets.env": "TOLLGATE_MINT=https://mint.example.com\nTOLLGATE_API_KEY=abc123\n" +
			// The daemon will not start without this, so any fixture that
			// claims to be healthy must include it.
			"TOLLGATE_OPERATOR_NSEC=nsec1" + strings.Repeat("q", 58) + "\n",
		"clients.conf": "client ap1 {\n	ipaddr = 203.0.113.7\n	secret = " +
			strings.Repeat("a1b2c3d4", 4) + "\n}\n",
	}
}

// The happy path must be genuinely quiet: a doctor that warns on a correct
// install trains operators to ignore it.
func TestDoctorPassesOnHealthyInstall(t *testing.T) {
	dir := writeDoctorFixture(t, healthyEnv(""))
	if err := os.MkdirAll(filepath.Join(dir, "wallet"), 0o700); err != nil {
		t.Fatal(err)
	}
	rep := runDoctor(doctorOptions{dir: dir, skipBinaryChecks: true, skipNetwork: true})
	if !rep.OK() {
		t.Fatalf("healthy install reported problems: %s", rep.Summary())
	}
	if len(rep.Warnings) != 0 {
		t.Fatalf("healthy install produced warnings, which teaches operators to ignore doctor: %v", rep.Warnings)
	}
}

// The placeholder secret is the single worst default in the repo: the shipped
// clients.conf uses `secret = tollgate`, so an operator who copies it ships a
// shared secret published on GitHub.
func TestDoctorFailsOnPlaceholderSecret(t *testing.T) {
	files := healthyEnv("")
	files["clients.conf"] = "client ap1 {\n\tipaddr = 203.0.113.7\n\tsecret = tollgate\n}\n"
	dir := writeDoctorFixture(t, files)
	rep := runDoctor(doctorOptions{dir: dir, skipBinaryChecks: true, skipNetwork: true})
	if rep.OK() {
		t.Fatal("placeholder shared secret reported as healthy; this is the published-secret case")
	}
	if !strings.Contains(rep.Summary(), "placeholder") {
		t.Fatalf("summary must name the placeholder problem, got: %s", rep.Summary())
	}
}

// An empty mint URL is not a warning. Every token gets rejected as untrusted,
// which looks like a mint problem and sends the operator debugging the wrong box.
func TestDoctorFailsOnMissingMint(t *testing.T) {
	files := healthyEnv("")
	files["secrets.env"] = "TOLLGATE_API_KEY=abc123\n"
	dir := writeDoctorFixture(t, files)
	rep := runDoctor(doctorOptions{dir: dir, skipBinaryChecks: true, skipNetwork: true})
	if rep.OK() {
		t.Fatal("missing TOLLGATE_MINT reported healthy")
	}
	if !strings.Contains(rep.Summary(), "TOLLGATE_MINT") {
		t.Fatalf("summary must name TOLLGATE_MINT, got: %s", rep.Summary())
	}
}

// World-readable secrets.env means the nsec is on disk for any local user.
func TestDoctorFailsOnLooseSecretsPermissions(t *testing.T) {
	dir := writeDoctorFixture(t, healthyEnv(""))
	p := filepath.Join(dir, "secrets.env")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	rep := runDoctor(doctorOptions{dir: dir, skipBinaryChecks: true, skipNetwork: true})
	if rep.OK() {
		t.Fatal("secrets.env mode 0644 reported healthy")
	}
	if !strings.Contains(rep.Summary(), "0600") {
		t.Fatalf("summary must say what mode is required, got: %s", rep.Summary())
	}
}

// A missing clients.conf is fine for a server-only install, but then no AP can
// authenticate, so it must be at least a warning, never silent.
func TestDoctorWarnsWhenNoClientIsConfigured(t *testing.T) {
	files := map[string]string{
		"secrets.env": "TOLLGATE_MINT=https://mint.example.com\n",
	}
	dir := writeDoctorFixture(t, files)
	rep := runDoctor(doctorOptions{dir: dir, skipBinaryChecks: true, skipNetwork: true})
	if rep.OK() && len(rep.Warnings) == 0 {
		t.Fatal("no clients.conf and no warning: an AP cannot authenticate and nothing says so")
	}
}

// The wallet dir is where a paid customer's money lands. Unwritable is fatal,
// and it must be detected before the first redemption, not during it.
func TestDoctorFailsOnUnwritableWalletDir(t *testing.T) {
	dir := writeDoctorFixture(t, healthyEnv(""))
	wallet := filepath.Join(dir, "wallet")
	// The fixture already made it 0700; chmod is what actually applies here
	// (MkdirAll on an existing dir is a no-op, which is how the first version of
	// this test silently passed a writable directory).
	if err := os.Chmod(wallet, 0o500); err != nil { // r-x only: no write
		t.Fatal(err)
	}
	rep := runDoctor(doctorOptions{dir: dir, walletDir: wallet, skipBinaryChecks: true, skipNetwork: true})
	if rep.OK() {
		t.Fatal("read-only wallet dir reported healthy; first redeem would fail after payment")
	}
	if !strings.Contains(rep.Summary(), "wallet") {
		t.Fatalf("summary must name the wallet dir, got: %s", rep.Summary())
	}
}

// Exit status is the contract scripts and docs rely on.
func TestDoctorExitCodeIsNonZeroOnFailure(t *testing.T) {
	dir := writeDoctorFixture(t, map[string]string{"secrets.env": ""})
	rep := runDoctor(doctorOptions{dir: dir, skipBinaryChecks: true, skipNetwork: true})
	if rep.ExitCode() == 0 {
		t.Fatal("a failing doctor must exit non-zero so `set -e` runbooks stop")
	}
}

// The daemon refuses to start without TOLLGATE_OPERATOR_NSEC: it needs the
// operator's Nostr key to derive the HMAC used for identity resolution. The
// observed consequence of its absence is not a clear message to the operator —
// it is a crash loop:
//
//	{"level":"ERROR","msg":"operator resolver","error":"operator resolver:
//	 TOLLGATE_OPERATOR_NSEC not set — HMAC key derivation requires operator
//	 nsec. Set TOLLGATE_OPERATOR_NSEC to your Nostr private key (nsec1...)"}
//
// repeated forever, with the container restarting each time. Found by running
// `init` then `compose up`: init does not emit this variable, so its own output
// cannot boot the daemon. Doctor must catch it before the operator starts
// anything, because the failure surfaces as an opaque restart loop.
func TestDoctorFailsOnMissingOperatorNsec(t *testing.T) {
	// Explicitly an install WITHOUT the key, since healthyEnv now has one.
	dir := writeDoctorFixture(t, map[string]string{
		"secrets.env":  "TOLLGATE_MINT=https://mint.example.com\nTOLLGATE_API_KEY=abc123\n",
		"clients.conf": "client ap1 {\n	ipaddr = 203.0.113.7\n	secret = " + strings.Repeat("a1b2c3d4", 4) + "\n}\n",
	})
	rep := runDoctor(doctorOptions{dir: dir, skipBinaryChecks: true, skipNetwork: true})
	if rep.OK() {
		t.Fatal("missing TOLLGATE_OPERATOR_NSEC reported healthy, but the daemon " +
			"refuses to start without it — the operator then faces a crash loop")
	}
	if !strings.Contains(rep.Summary(), "TOLLGATE_OPERATOR_NSEC") {
		t.Fatalf("summary must name TOLLGATE_OPERATOR_NSEC so the operator knows what to set, got: %s", rep.Summary())
	}
}

// A present-but-malformed key is worse than a missing one: the daemon starts and
// derives a different HMAC than the operator expects, so identities silently
// fail to match. Doctor must reject anything that is not an nsec1... bech32 key.
func TestDoctorFailsOnMalformedOperatorNsec(t *testing.T) {
	files := healthyEnv("")
	files["secrets.env"] += "TOLLGATE_OPERATOR_NSEC=not-a-valid-key\n"
	dir := writeDoctorFixture(t, files)
	rep := runDoctor(doctorOptions{dir: dir, skipBinaryChecks: true, skipNetwork: true})
	if rep.OK() {
		t.Fatal("malformed TOLLGATE_OPERATOR_NSEC reported healthy")
	}
	if !strings.Contains(rep.Summary(), "TOLLGATE_OPERATOR_NSEC") {
		t.Fatalf("summary must name TOLLGATE_OPERATOR_NSEC, got: %s", rep.Summary())
	}
}

// And the healthy case must stay quiet: a well-formed nsec must not warn.
func TestDoctorAcceptsWellFormedOperatorNsec(t *testing.T) {
	files := healthyEnv("")
	// Valid bech32 nsec: correct hrp, separator, and 52 data chars (32-byte key).
	files["secrets.env"] += "TOLLGATE_OPERATOR_NSEC=" +
		"nsec1" + strings.Repeat("q", 58) + "\n"
	dir := writeDoctorFixture(t, files)
	rep := runDoctor(doctorOptions{dir: dir, skipBinaryChecks: true, skipNetwork: true})
	if !rep.OK() {
		t.Fatalf("well-formed nsec reported as a problem: %s", rep.Summary())
	}
}
