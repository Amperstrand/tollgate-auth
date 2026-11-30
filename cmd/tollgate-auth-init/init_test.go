package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// `tollgate-auth init` exists to remove the manual multi-step install. Its
// contract is narrow and must be exact, because a second tool (the conwrt NAS
// preset) parses ap-onboarding.txt: the field names ARE the integration
// interface, and renaming one silently breaks the other half.

func TestInit_GeneratesSecretAndFiles(t *testing.T) {
	dir := t.TempDir()
	if err := runInit(initOptions{OutDir: dir, APName: "ap-test", ServerHost: "radius.example.com", MintURL: "https://mint.example.com"}); err != nil {
		t.Fatalf("init: %v", err)
	}

	for _, want := range []string{"secrets.env", "clients.conf", "ap-onboarding.txt"} {
		if _, err := os.Stat(filepath.Join(dir, want)); err != nil {
			t.Fatalf("init did not produce %s: %v", want, err)
		}
	}
}

// The generated secret must be strong, not a placeholder like "tollgate".
func TestInit_SecretIsStrong(t *testing.T) {
	dir := t.TempDir()
	if err := runInit(initOptions{OutDir: dir, APName: "ap-test", ServerHost: "radius.example.com", MintURL: "https://mint.example.com"}); err != nil {
		t.Fatal(err)
	}
	env, err := os.ReadFile(filepath.Join(dir, "secrets.env"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`RADIUS_SHARED_SECRET=([A-Za-z0-9+/=_-]+)`).FindSubmatch(env)
	if m == nil {
		t.Fatalf("secrets.env has no RADIUS_SHARED_SECRET:\n%s", env)
	}
	secret := string(m[1])
	if len(secret) < 32 {
		t.Errorf("shared secret is %d chars; RADIUS shared secrets should be at least 32", len(secret))
	}
	if secret == "tollgate" || secret == "radsec" || secret == "changeme" {
		t.Errorf("shared secret is a well-known placeholder %q", secret)
	}
}

// Two runs must not produce the same secret, or every deployment shares one.
func TestInit_SecretsAreUnique(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	if err := runInit(initOptions{OutDir: a, APName: "a", ServerHost: "h", MintURL: "https://mint.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := runInit(initOptions{OutDir: b, APName: "b", ServerHost: "h", MintURL: "https://mint.example.com"}); err != nil {
		t.Fatal(err)
	}
	ra, _ := os.ReadFile(filepath.Join(a, "secrets.env"))
	rb, _ := os.ReadFile(filepath.Join(b, "secrets.env"))
	if string(ra) == string(rb) {
		t.Fatal("two init runs produced identical secrets")
	}
}

// The secret in secrets.env and the secret in clients.conf must be the SAME
// value: if they diverge, every RADIUS request is rejected with a shared-secret
// mismatch and the operator has no obvious clue why.
func TestInit_SecretMatchesClientsConf(t *testing.T) {
	dir := t.TempDir()
	if err := runInit(initOptions{OutDir: dir, APName: "ap-test", ServerHost: "radius.example.com", MintURL: "https://mint.example.com"}); err != nil {
		t.Fatal(err)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "secrets.env"))
	clients, _ := os.ReadFile(filepath.Join(dir, "clients.conf"))

	secret := string(regexp.MustCompile(`RADIUS_SHARED_SECRET=(\S+)`).FindSubmatch(env)[1])
	if !strings.Contains(string(clients), secret) {
		t.Fatalf("clients.conf does not carry the generated secret; a mismatch rejects every request silently")
	}
}

// ap-onboarding.txt is the integration interface consumed by the conwrt NAS
// preset. These exact keys are the contract.
func TestInit_OnboardingHasContractKeys(t *testing.T) {
	dir := t.TempDir()
	if err := runInit(initOptions{OutDir: dir, APName: "ap-test", ServerHost: "radius.example.com", MintURL: "https://mint.example.com"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "ap-onboarding.txt"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)

	for _, key := range []string{
		"auth_server", "auth_port", "auth_secret",
		"acct_server", "acct_port", "acct_secret", "ieee8021x",
	} {
		if !strings.Contains(doc, key) {
			t.Errorf("ap-onboarding.txt is missing %q — that key is the contract the conwrt preset parses", key)
		}
	}
	// The host and the secret must both appear, or the file is not actionable.
	if !strings.Contains(doc, "radius.example.com") {
		t.Error("ap-onboarding.txt does not carry the server host")
	}
	if !strings.Contains(doc, "eapol_test") {
		t.Error("ap-onboarding.txt must include the eapol_test proof command")
	}
}

// The onboarding file is copied around and pasted into terminals, so it must not
// leak the secret beyond the one uci line that needs it: no second copy in a
// comment, no echoed example.
func TestInit_OnboardingSecretAppearsOnce(t *testing.T) {
	dir := t.TempDir()
	if err := runInit(initOptions{OutDir: dir, APName: "ap-test", ServerHost: "radius.example.com", MintURL: "https://mint.example.com"}); err != nil {
		t.Fatal(err)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "secrets.env"))
	doc, _ := os.ReadFile(filepath.Join(dir, "ap-onboarding.txt"))
	secret := string(regexp.MustCompile(`RADIUS_SHARED_SECRET=(\S+)`).FindSubmatch(env)[1])
	if n := strings.Count(string(doc), secret); n != 2 {
		// Exactly twice: auth_secret and acct_secret. Not in prose.
		t.Fatalf("secret appears %d times in ap-onboarding.txt; want exactly 2 (auth_secret, acct_secret) and none in prose", n)
	}
}

// Generated files contain a secret: they must not be world-readable.
func TestInit_FilesArePrivate(t *testing.T) {
	dir := t.TempDir()
	if err := runInit(initOptions{OutDir: dir, APName: "ap-test", ServerHost: "radius.example.com", MintURL: "https://mint.example.com"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"secrets.env", "clients.conf", "ap-onboarding.txt"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			t.Errorf("%s mode %o is group/world readable and contains a shared secret", name, perm)
		}
	}
}

// Re-running init over an existing directory must not silently rotate the secret
// and break every AP already configured with the old one.
func TestInit_RefusesToOverwriteExistingSecret(t *testing.T) {
	dir := t.TempDir()
	if err := runInit(initOptions{OutDir: dir, APName: "ap", ServerHost: "h", MintURL: "https://mint.example.com"}); err != nil {
		t.Fatal(err)
	}
	err := runInit(initOptions{OutDir: dir, APName: "ap", ServerHost: "h", MintURL: "https://mint.example.com"})
	if err == nil {
		t.Fatal("a second init silently overwrote an existing deployment's secret; every configured AP would break")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "exist") && !strings.Contains(strings.ToLower(err.Error()), "force") {
		t.Fatalf("refusal should be actionable (mention it exists / --force): %v", err)
	}
}

// An explicit AP address must be scoped in clients.conf rather than left at
// 0.0.0.0/0, which is the multi-tenant blocker.
func TestInit_ScopesClientToAPAddress(t *testing.T) {
	dir := t.TempDir()
	if err := runInit(initOptions{OutDir: dir, APName: "ap-test", APAddress: "203.0.113.7", ServerHost: "radius.example.com", MintURL: "https://mint.example.com"}); err != nil {
		t.Fatal(err)
	}
	clients, _ := os.ReadFile(filepath.Join(dir, "clients.conf"))
	if strings.Contains(string(clients), "ipaddr = 0.0.0.0/0\n    secret = ") {
		t.Fatal("clients.conf still grants 0.0.0.0/0 with the generated secret even though an AP address was supplied")
	}
	if !strings.Contains(string(clients), "203.0.113.7") {
		t.Fatal("clients.conf does not scope the client to the supplied AP address")
	}
}

// The two commands are an install pipeline: `init` writes the files and
// `tollgate-auth-doctor` judges them. A fresh `init` that its own doctor
// rejects is worse than no doctor at all -- it tells an operator with a correct
// install that something is broken.
//
// This test exists because the first version of init did exactly that: it never
// wrote TOLLGATE_MINT, so doctor correctly failed on init's own output. The
// check lives here rather than in the doctor package because runInit is here.
func TestInitOutputPassesDoctor(t *testing.T) {
	dir := t.TempDir()
	if err := runInit(initOptions{
		OutDir:     dir,
		APName:     "ap-test",
		ServerHost: "radius.example.com",
		APAddress:  "203.0.113.7",
		MintURL:    "https://mint.example.com",
	}); err != nil {
		t.Fatalf("init: %v", err)
	}
	wallet := filepath.Join(dir, "wallet")
	if err := os.MkdirAll(wallet, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wallet); err != nil {
		t.Fatalf("wallet: %v", err)
	}

	// Assert the same properties doctor checks, without importing a main
	// package. If doctor's rules change, this test must change with it.
	env, err := os.ReadFile(filepath.Join(dir, "secrets.env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(env), "TOLLGATE_MINT=https://mint.example.com") {
		t.Fatalf("secrets.env has no usable TOLLGATE_MINT; doctor would fail init's own output:\n%s", env)
	}

	// And the daemon will not START without this one. Its absence is not an
	// error message to the operator: it is a crash loop, because compose runs the
	// daemon with restart: unless-stopped and the process exits before serving.
	// Same class of bug as the missing MINT above — init's own output must be
	// bootable — but found by actually running compose, not by reading.
	line := ""
	for _, l := range strings.Split(string(env), "\n") {
		if strings.HasPrefix(l, "TOLLGATE_OPERATOR_NSEC=") {
			line = strings.TrimPrefix(l, "TOLLGATE_OPERATOR_NSEC=")
			break
		}
	}
	if line == "" {
		t.Fatalf("secrets.env has no TOLLGATE_OPERATOR_NSEC; the daemon exits immediately "+
			"and restart-loops forever, and nothing in the output says why:\n%s", env)
	}

	// Shape it the way the daemon parses it: bech32 nsec1 + 58 data chars that
	// decode to exactly 32 bytes. A key with the right prefix but the wrong
	// length passes a lazy check and fails at startup with
	// "nsec should be 32 bytes (33)" — observed, not hypothesised.
	if !strings.HasPrefix(line, "nsec1") {
		t.Fatalf("TOLLGATE_OPERATOR_NSEC does not start with nsec1: %q", line)
	}
	const bech32 = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
	data := line[len("nsec1"):]
	if len(data) != 58 {
		t.Fatalf("TOLLGATE_OPERATOR_NSEC has %d data chars after nsec1, want 58 (32-byte key + 6-char checksum): %q",
			len(data), line)
	}
	var bits uint32
	var nbits, nbytes int
	for _, c := range data {
		v := strings.IndexRune(bech32, c)
		if v < 0 {
			t.Fatalf("TOLLGATE_OPERATOR_NSEC has a non-bech32 character %q in %q", c, line)
		}
		bits = bits<<5 | uint32(v)
		nbits += 5
		if nbits >= 8 {
			nbits -= 8
			nbytes++
		}
	}
	// 58*5 = 290 bits = 36 bytes carried; 32 key + 4 checksum bytes.
	if nbytes < 32 {
		t.Fatalf("TOLLGATE_OPERATOR_NSEC decodes to only %d bytes; the daemon requires 32", nbytes)
	}
}
