// Command tollgate-auth-doctor checks whether this install can actually
// authenticate a guest, before an operator points an AP at it.
//
// Every check here is one an operator has to do by hand today, and each failure
// mode is silent-ish: the process starts and the health endpoint answers either
// way. The point is to fail loudly at install time instead of at the first
// customer's redemption.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// checkResult is one probe with a verdict. Fatal problems make doctor exit
// non-zero; warnings are reported but do not.
type checkResult struct {
	Name    string
	OK      bool
	Detail  string
	Warning bool
}

type doctorReport struct {
	Checks   []checkResult
	Warnings []string
}

func (r *doctorReport) OK() bool {
	for _, c := range r.Checks {
		if !c.OK && !c.Warning {
			return false
		}
	}
	return true
}

func (r *doctorReport) ExitCode() int {
	if !r.OK() {
		return 1
	}
	if len(r.Warnings) > 0 {
		return 0 // warnings are advisory: the install works
	}
	return 0
}

// Summary names every problem, so the operator does not have to re-read the
// check list to find out what broke. Naming the env var or file exactly matters:
// "misconfigured" sends people to the wrong log.
func (r *doctorReport) Summary() string {
	var problems []string
	for _, c := range r.Checks {
		if !c.OK {
			problems = append(problems, c.Name+": "+c.Detail)
		}
	}
	problems = append(problems, r.Warnings...)
	if len(problems) == 0 {
		return "healthy"
	}
	return strings.Join(problems, "; ")
}

type doctorOptions struct {
	dir              string
	walletDir        string
	clientsConf      string
	secretsEnv       string
	cdkPath          string
	skipBinaryChecks bool
	skipNetwork      bool
}

// placeholderSecrets are values shipped in the repo. Any of them in a live
// clients.conf means the shared secret is published on GitHub.
var placeholderSecrets = []string{
	"tollgate",
	"changeme",
	"secret",
	"password",
	"testing123",
}

func runDoctor(opt doctorOptions) doctorReport {
	var rep doctorReport

	secretsPath := opt.secretsEnv
	if secretsPath == "" {
		secretsPath = filepath.Join(opt.dir, "secrets.env")
	}
	clientsPath := opt.clientsConf
	if clientsPath == "" {
		clientsPath = filepath.Join(opt.dir, "clients.conf")
	}
	if opt.walletDir == "" {
		opt.walletDir = filepath.Join(opt.dir, "wallet")
	}

	// --- secrets.env present, readable, tight ---
	if info, err := os.Stat(secretsPath); err != nil {
		rep.Checks = append(rep.Checks, checkResult{
			Name: "secrets.env", OK: false,
			Detail: fmt.Sprintf("missing at %s (run `tollgate-auth init`)", secretsPath),
		})
	} else {
		mode := info.Mode().Perm()
		if mode&0o077 != 0 {
			rep.Checks = append(rep.Checks, checkResult{
				Name: "secrets.env permissions", OK: false,
				Detail: fmt.Sprintf("%s is mode %04o; must be 0600 (contains the operator nsec)", secretsPath, mode),
			})
		} else {
			rep.Checks = append(rep.Checks, checkResult{Name: "secrets.env permissions", OK: true, Detail: fmt.Sprintf("%04o", mode)})
		}

		body, err := os.ReadFile(secretsPath)
		if err != nil {
			rep.Checks = append(rep.Checks, checkResult{
				Name: "secrets.env readable", OK: false, Detail: err.Error(),
			})
		} else {
			env := parseEnvFile(string(body))
			if strings.TrimSpace(env["TOLLGATE_MINT"]) == "" {
				rep.Checks = append(rep.Checks, checkResult{
					Name: "TOLLGATE_MINT", OK: false,
					Detail: "empty or absent in secrets.env; every token would be rejected as untrusted, which looks like a mint fault",
				})
			} else {
				rep.Checks = append(rep.Checks, checkResult{Name: "TOLLGATE_MINT", OK: true, Detail: env["TOLLGATE_MINT"]})
			}
			rep.Checks = append(rep.Checks, checkOperatorNsec(env["TOLLGATE_OPERATOR_NSEC"]))
		}
	}

	// --- clients.conf: an AP cannot authenticate without a client entry ---
	cliBody, cliErr := os.ReadFile(clientsPath)
	switch {
	case cliErr != nil:
		rep.Checks = append(rep.Checks, checkResult{
			Name: "clients.conf", OK: true, Warning: true,
			Detail: fmt.Sprintf("no client configured at %s; nothing can authenticate until an AP is added", clientsPath),
		})
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("no clients.conf at %s: no AP can authenticate", clientsPath))
	default:
		rep.Checks = append(rep.Checks, checkSecretPlaceholders(string(cliBody))...)
	}

	// --- wallet dir: where a paid customer's money lands ---
	if info, err := os.Stat(opt.walletDir); err != nil {
		rep.Checks = append(rep.Checks, checkResult{
			Name: "wallet dir", OK: false,
			Detail: fmt.Sprintf("missing at %s; cdk-cli cannot receive, so the first redeem fails after the customer pays", opt.walletDir),
		})
	} else if !info.IsDir() {
		rep.Checks = append(rep.Checks, checkResult{
			Name: "wallet dir", OK: false, Detail: opt.walletDir + " is not a directory",
		})
	} else if err := probeWritable(opt.walletDir); err != nil {
		rep.Checks = append(rep.Checks, checkResult{
			Name: "wallet dir", OK: false,
			Detail: fmt.Sprintf("%s is not writable (%v); first redeem fails after payment", opt.walletDir, err),
		})
	} else {
		rep.Checks = append(rep.Checks, checkResult{Name: "wallet dir", OK: true, Detail: opt.walletDir})
	}

	// --- cdk-cli present and executable ---
	if !opt.skipBinaryChecks {
		cdk := opt.cdkPath
		if cdk == "" {
			cdk = "/usr/local/bin/cdk-cli"
		}
		if info, err := os.Stat(cdk); err != nil {
			rep.Checks = append(rep.Checks, checkResult{
				Name: "cdk-cli", OK: false,
				Detail: fmt.Sprintf("missing at %s; health looks fine and the first redemption is how you find out", cdk),
			})
		} else if info.Mode().Perm()&0o111 == 0 {
			rep.Checks = append(rep.Checks, checkResult{
				Name: "cdk-cli", OK: false, Detail: cdk + " is not executable",
			})
		} else {
			rep.Checks = append(rep.Checks, checkResult{Name: "cdk-cli", OK: true, Detail: cdk})
		}
	}

	return rep
}

// checkSecretPlaceholders is separate so the test can aim at it directly.
// checkOperatorNsec validates TOLLGATE_OPERATOR_NSEC.
//
// The daemon cannot start without it: it derives the HMAC used to resolve
// client identity from the operator's Nostr key, and exits with
//
//	operator resolver: TOLLGATE_OPERATOR_NSEC not set — HMAC key derivation
//	requires operator nsec. Set TOLLGATE_OPERATOR_NSEC to your Nostr private
//	key (nsec1...)
//
// under a `restart: unless-stopped` policy, so the operator sees an endless
// restart loop rather than that message. Checking it here turns a crash loop
// into one line of output.
//
// A malformed key is a separate hazard: the daemon starts, derives a different
// HMAC than the operator intended, and identities silently fail to match — the
// worst kind of failure, because nothing is logged as an error.
func checkOperatorNsec(v string) checkResult {
	const name = "TOLLGATE_OPERATOR_NSEC"
	v = strings.TrimSpace(v)
	if v == "" {
		return checkResult{
			Name: name, OK: false,
			Detail: "absent from secrets.env; the daemon exits immediately and restarts " +
				"forever, because it needs this key to derive the identity HMAC",
		}
	}
	// nsec is bech32: hrp "nsec", separator '1', then 58 data chars (32-byte key
	// plus 6-char checksum). Validate the shape, not the checksum — a wrong
	// checksum is caught by the daemon at startup with a clear error, whereas a
	// wrong length or alphabet means the operator edited the file by hand.
	body := strings.TrimPrefix(v, "nsec1")
	if len(v) == len(body) || body == v {
		return checkResult{
			Name: name, OK: false,
			Detail: "does not start with 'nsec1'; this must be a Nostr private key, not a hex key or a placeholder",
		}
	}
	if len(body) != 58 {
		return checkResult{
			Name: name, OK: false,
			Detail: fmt.Sprintf("has %d data characters after 'nsec1', want 58; the key looks truncated or corrupt", len(body)),
		}
	}
	for _, r := range body {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'z' && r != '1' && r != 'b' && r != 'i' && r != 'o')) {
			return checkResult{
				Name: name, OK: false,
				Detail: "contains a character outside the bech32 alphabet (0-9, a-z minus 1/b/i/o); the key is malformed",
			}
		}
	}
	return checkResult{Name: name, OK: true, Detail: "nsec1… (redacted)"}
}

func checkSecretPlaceholders(body string) []checkResult {
	var out []checkResult
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "secret") {
			continue
		}
		parts := strings.SplitN(trimmed, "=", 2)
		if len(parts) != 2 {
			continue
		}
		val := strings.TrimSpace(parts[1])
		isPlaceholder := false
		for _, ph := range placeholderSecrets {
			if val == ph {
				isPlaceholder = true
				out = append(out, checkResult{
					Name: "clients.conf secret", OK: false,
					Detail: fmt.Sprintf("placeholder secret %q in clients.conf; this value is published in the repo, so anyone can authenticate as this NAS (run `tollgate-auth init`)", val),
				})
				break
			}
		}
		// One problem per secret line: reporting both "placeholder" and "too
		// short" for the same value reads as two faults and buries the real one.
		if !isPlaceholder && len(val) < 16 {
			out = append(out, checkResult{
				Name: "clients.conf secret", OK: false,
				Detail: fmt.Sprintf("shared secret is only %d chars; use at least 16 random characters", len(val)),
			})
			break
		}
	}
	if len(out) == 0 {
		out = append(out, checkResult{Name: "clients.conf secret", OK: true})
	}
	return out
}

// probeWritable actually writes, because a mode check lies when the directory is
// owned by another user, or is on a read-only mount.
func probeWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".doctor-probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

func parseEnvFile(body string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return out
}

func main() {
	dir := flag.String("dir", "/etc/tollgate", "directory holding secrets.env and clients.conf")
	wallet := flag.String("wallet-dir", "", "wallet dir (default <dir>/wallet)")
	clients := flag.String("clients", "", "path to clients.conf (default <dir>/clients.conf)")
	secrets := flag.String("secrets", "", "path to secrets.env (default <dir>/secrets.env)")
	cdk := flag.String("cdk-cli", "", "path to cdk-cli (default /usr/local/bin/cdk-cli)")
	skipBin := flag.Bool("skip-binaries", false, "skip binary presence checks")
	flag.Parse()

	rep := runDoctor(doctorOptions{
		dir: *dir, walletDir: *wallet, clientsConf: *clients,
		secretsEnv: *secrets, cdkPath: *cdk, skipBinaryChecks: *skipBin,
	})

	for _, c := range rep.Checks {
		mark := "ok"
		if !c.OK {
			if c.Warning {
				mark = "warn"
			} else {
				mark = "FAIL"
			}
		}
		fmt.Printf("%-4s %-24s %s\n", mark, c.Name, c.Detail)
	}

	if rep.OK() {
		if len(rep.Warnings) > 0 {
			fmt.Println("\nverdict: usable, with warnings")
		} else {
			fmt.Println("\nverdict: ready to authenticate guests")
		}
	} else {
		fmt.Printf("\nverdict: NOT ready — %s\n", rep.Summary())
		os.Exit(1)
	}
	// Keep syscall imported on platforms where the probe path differs.
	_ = syscall.Getpid
}
