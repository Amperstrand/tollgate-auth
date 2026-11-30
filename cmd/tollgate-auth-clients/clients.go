// Command tollgate-auth-clients manages per-AP RADIUS client stanzas.
//
// The shipped config has one `client all_clients { ipaddr = 0.0.0.0/0 }` stanza
// with a single secret. That works for one AP on a desk and is unsafe for
// anything else: a secret leaked from one customer's AP authenticates every
// other customer's AP, and FreeRADIUS cannot distinguish them because they all
// arrive as the same client. Accounting records become unattributable too, which
// is exactly what a hosted operator needs to bill.
//
// This tool writes one stanza per AP. The invariants that matter:
//
//   - adding an AP never rewrites another AP's stanza
//   - rotating one secret never disturbs another
//   - the 0.0.0.0/0 catch-all is removed once per-AP stanzas exist, because it
//     still authenticates any unknown host with the shared secret
//   - specific stanzas precede any catch-all, since FreeRADIUS takes the first
//     match and a catch-all above a specific AP shadows it
package main

import (
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type clientSpec struct {
	Name    string
	Address string
	Secret  string
}

const minSecretLen = 16

// nameRe and addrRe are the shell/conf-safety gates. A name or address lands in
// a conf file unquoted, so a newline or brace would inject an entire extra
// client stanza -- which for RADIUS means injecting a NAS.
var (
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)
	addrRe = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,3}){3}(/[0-9]{1,2})?$`)
)

func validateSpec(c clientSpec) error {
	if !nameRe.MatchString(c.Name) {
		return fmt.Errorf("client name %q must be alphanumeric with '-', '_' (got %q)", c.Name, c.Name)
	}
	if !addrRe.MatchString(c.Address) {
		return fmt.Errorf("client address %q must be an IPv4 literal or CIDR, e.g. 203.0.113.10 or 203.0.113.0/24", c.Address)
	}
	if len(c.Secret) < minSecretLen {
		return fmt.Errorf("secret must be at least %d characters (got %d); this is the credential guarding the auth path", minSecretLen, len(c.Secret))
	}
	for _, ph := range []string{"tollgate", "changeme", "secret", "password", "testing123", "radsec"} {
		if c.Secret == ph {
			return fmt.Errorf("secret %q is a published placeholder; generate one with `tollgate-auth init`", ph)
		}
	}
	if strings.ContainsAny(c.Secret, " \t\n\r\"{}") {
		return errors.New("secret must not contain whitespace, quotes, or braces")
	}
	return nil
}

// clientBlock is one `client NAME { ... }` stanza, captured whole so a rewrite
// can preserve everything it does not own.
type clientBlock struct {
	Name  string
	Start int
	End   int // exclusive
	Body  string
}

var clientHeaderRe = regexp.MustCompile(`(?m)^client\s+([A-Za-z0-9_.:-]+)\s*\{`)

func parseClients(conf string) []clientBlock {
	var out []clientBlock
	locs := clientHeaderRe.FindAllStringSubmatchIndex(conf, -1)
	for _, loc := range locs {
		name := conf[loc[2]:loc[3]]
		start := strings.LastIndex(conf[:loc[0]], "\n") + 1
		// Find the matching close brace at line start.
		rest := conf[loc[1]:]
		closeRel := -1
		for i := 0; i < len(rest); i++ {
			if rest[i] == '}' && (i+1 == len(rest) || rest[i+1] == '\n') {
				closeRel = i
				break
			}
		}
		if closeRel < 0 {
			continue
		}
		end := loc[1] + closeRel + 1
		out = append(out, clientBlock{Name: name, Start: start, End: end, Body: conf[start:end]})
	}
	return out
}

// upsertClient writes or replaces exactly one stanza and leaves every other byte
// of the file alone.
func upsertClient(path string, c clientSpec) error {
	if err := validateSpec(c); err != nil {
		return err
	}

	conf := ""
	if b, err := os.ReadFile(path); err == nil {
		conf = string(b)
	} else if !os.IsNotExist(err) {
		return err
	}

	block := fmt.Sprintf("client %s {\n    ipaddr = %s\n    secret = %s\n}", c.Name, c.Address, c.Secret)

	blocks := parseClients(conf)
	var existing *clientBlock
	for i := range blocks {
		if blocks[i].Name == c.Name {
			existing = &blocks[i]
			break
		}
	}

	switch {
	case existing != nil:
		// Replace in place: preserves position, and therefore preserves the
		// ordering invariant that specific stanzas come before any catch-all.
		conf = conf[:existing.Start] + block + conf[existing.End:]
	default:
		if strings.TrimSpace(conf) != "" && !strings.HasSuffix(conf, "\n") {
			conf += "\n"
		}
		// New stanzas go ABOVE any catch-all, so a specific AP is never shadowed.
		if idx := catchAllIndex(conf); idx >= 0 {
			conf = conf[:idx] + block + "\n\n" + conf[idx:]
		} else {
			conf += "\n" + block + "\n"
		}
	}

	// A 0.0.0.0/0 stanza alongside per-AP stanzas re-opens the hole it was
	// supposed to close: unknown hosts still authenticate with the shared secret.
	conf = removeCatchAll(conf)

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	// Same tmp+rename discipline as the session store: FreeRADIUS re-reads this
	// file on reload, and a half-written clients.conf is an auth outage.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(conf), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// catchAllIndex returns the byte offset of a 0.0.0.0/0 stanza, or -1.
func catchAllIndex(conf string) int {
	for _, b := range parseClients(conf) {
		if strings.Contains(b.Body, "0.0.0.0/0") {
			return b.Start
		}
	}
	return -1
}

func removeCatchAll(conf string) string {
	for {
		idx := catchAllIndex(conf)
		if idx < 0 {
			return conf
		}
		var target clientBlock
		for _, b := range parseClients(conf) {
			if b.Start == idx {
				target = b
				break
			}
		}
		start := target.Start
		// Also eat the blank line the stanza left behind.
		if strings.HasPrefix(conf[target.End:], "\n\n") {
			conf = conf[:start] + conf[target.End+2:]
		} else if strings.HasPrefix(conf[target.End:], "\n") {
			conf = conf[:start] + conf[target.End+1:]
		} else {
			conf = conf[:start] + conf[target.End:]
		}
	}
}

// validateClientOrder enforces that no catch-all precedes a specific stanza.
func validateClientOrder(conf string) error {
	seenCatchAll := false
	for _, b := range parseClients(conf) {
		if strings.Contains(b.Body, "0.0.0.0/0") {
			seenCatchAll = true
			continue
		}
		if seenCatchAll {
			return fmt.Errorf("client %q is specific but follows a 0.0.0.0/0 stanza; FreeRADIUS takes the first match, so this AP is shadowed and authenticates with the catch-all secret", b.Name)
		}
	}
	return nil
}

func randomSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	out := make([]byte, len(b))
	for i, v := range b {
		out[i] = alphabet[int(v)%len(alphabet)]
	}
	return string(out), nil
}

func main() {
	path := flag.String("file", "/etc/freeradius/3.0/clients.conf", "path to clients.conf")
	name := flag.String("name", "", "client (AP) name, e.g. ap-site-a")
	addr := flag.String("address", "", "AP IPv4 address or CIDR")
	secret := flag.String("secret", "", "shared secret; generated when omitted")
	check := flag.Bool("check", false, "only validate ordering of an existing file")
	flag.Parse()

	if *check {
		b, err := os.ReadFile(*path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tollgate-auth-clients: %v\n", err)
			os.Exit(1)
		}
		if err := validateClientOrder(string(b)); err != nil {
			fmt.Fprintf(os.Stderr, "tollgate-auth-clients: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("%s: client ordering ok\n", *path)
		return
	}

	if *name == "" || *addr == "" {
		fmt.Fprintln(os.Stderr, "tollgate-auth-clients: -name and -address are required")
		os.Exit(2)
	}
	if *secret == "" {
		s, err := randomSecret()
		if err != nil {
			fmt.Fprintf(os.Stderr, "tollgate-auth-clients: %v\n", err)
			os.Exit(1)
		}
		*secret = s
	}

	if err := upsertClient(*path, clientSpec{Name: *name, Address: *addr, Secret: *secret}); err != nil {
		fmt.Fprintf(os.Stderr, "tollgate-auth-clients: %v\n", err)
		os.Exit(1)
	}

	b, _ := os.ReadFile(*path)
	if err := validateClientOrder(string(b)); err != nil {
		fmt.Fprintf(os.Stderr, "tollgate-auth-clients: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("wrote client %s (%s) to %s\n", *name, *addr, *path)
	if *secret != "" {
		// Printed once so the operator can paste it into the AP. It is also in the
		// file; this line just saves grepping for it.
		fmt.Printf("shared secret: %s\n", *secret)
	}
}
