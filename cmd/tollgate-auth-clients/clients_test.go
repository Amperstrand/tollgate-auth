package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Per-AP RADIUS secrets.
//
// Today every AP shares one secret across `0.0.0.0/0`. That is fine for one
// router on a desk and fatal for anything hosted: one leaked secret from one
// customer's AP authenticates every other customer's AP, and FreeRADIUS cannot
// tell the requests apart because they all arrive as the same client.
//
// Per-AP stanzas fix the attribution problem too -- with `ipaddr = 0.0.0.0/0`
// there is no way to know which AP sent an accounting record, which is exactly
// what a hosted operator needs to bill.
//
// The security property that matters: adding an AP must never require editing,
// loosening, or re-reading another AP's stanza, and rotating one AP's secret
// must not touch any other.

func readConf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(b)
}

// Adding a second AP must leave the first byte-identical. This is the whole
// point of per-AP stanzas; if appending rewrites the file, rotation becomes a
// fleet-wide outage waiting to happen.
func TestAddAPLeavesExistingStanzasUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "clients.conf")

	if err := upsertClient(path, clientSpec{Name: "ap-site-a", Address: "203.0.113.10", Secret: strings.Repeat("a", 24)}); err != nil {
		t.Fatal(err)
	}
	first := readConf(t, path)

	if err := upsertClient(path, clientSpec{Name: "ap-site-b", Address: "203.0.113.11", Secret: strings.Repeat("b", 24)}); err != nil {
		t.Fatal(err)
	}
	after := readConf(t, path)

	if !strings.Contains(after, first[strings.Index(first, "client ap-site-a"):strings.Index(first, "}\n\n")+2]) {
		t.Fatalf("adding a second AP altered the first stanza.\nbefore:\n%s\nafter:\n%s", first, after)
	}
	if !strings.Contains(after, "client ap-site-b") {
		t.Fatalf("second AP not written:\n%s", after)
	}
}

// Rotating one secret must not touch another AP's stanza.
func TestRotateOneAPDoesNotTouchAnother(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "clients.conf")

	if err := upsertClient(path, clientSpec{Name: "ap-a", Address: "203.0.113.10", Secret: strings.Repeat("a", 24)}); err != nil {
		t.Fatal(err)
	}
	if err := upsertClient(path, clientSpec{Name: "ap-b", Address: "203.0.113.11", Secret: strings.Repeat("b", 24)}); err != nil {
		t.Fatal(err)
	}

	if err := upsertClient(path, clientSpec{Name: "ap-a", Address: "203.0.113.10", Secret: strings.Repeat("c", 24)}); err != nil {
		t.Fatal(err)
	}
	body := readConf(t, path)

	if !strings.Contains(body, "secret = "+strings.Repeat("c", 24)) {
		t.Fatalf("ap-a secret was not rotated:\n%s", body)
	}
	if !strings.Contains(body, "secret = "+strings.Repeat("b", 24)) {
		t.Fatalf("rotating ap-a destroyed ap-b's secret -- this is the fleet-wide-outage bug:\n%s", body)
	}
	if n := strings.Count(body, "client ap-a"); n != 1 {
		t.Fatalf("rotation duplicated the stanza (%d copies of 'client ap-a'):\n%s", n, body)
	}
}

// A bare 0.0.0.0/0 catch-all next to per-AP stanzas re-opens the hole: FreeRADIUS
// matches the most specific client, but the catch-all still authenticates anyone
// who is not a known AP with the shared secret.
func TestUpsertRemovesCatchAllWhenPerAPIsUsed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "clients.conf")

	legacy := "client all_clients {\n    ipaddr = 0.0.0.0/0\n    secret = tollgate\n}\n"
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := upsertClient(path, clientSpec{Name: "ap-a", Address: "203.0.113.10", Secret: strings.Repeat("a", 24)}); err != nil {
		t.Fatal(err)
	}
	body := readConf(t, path)

	if strings.Contains(body, "0.0.0.0/0") {
		t.Fatalf("catch-all 0.0.0.0/0 survived per-AP setup; any unknown host still authenticates:\n%s", body)
	}
}

// Ordering: FreeRADIUS picks the first matching client, so a catch-all placed
// above a specific AP shadows it and the AP silently authenticates with the
// wrong secret.
func TestSpecificStanzaPrecedesCatchAll(t *testing.T) {
	conf := "client all_clients {\n    ipaddr = 0.0.0.0/0\n    secret = tollgate\n}\n\n" +
		"client ap-a {\n    ipaddr = 203.0.113.10\n    secret = " + strings.Repeat("a", 24) + "\n}\n"
	if err := validateClientOrder(conf); err == nil {
		t.Fatal("catch-all before a specific stanza accepted; the specific AP is shadowed")
	}

	good := "client ap-a {\n    ipaddr = 203.0.113.10\n    secret = " + strings.Repeat("a", 24) + "\n}\n\n" +
		"client all_clients {\n    ipaddr = 0.0.0.0/0\n    secret = tollgate\n}\n"
	if err := validateClientOrder(good); err != nil {
		t.Fatalf("correct ordering rejected: %v", err)
	}
}

// A short secret is brute-forceable, and this is the credential that guards the
// auth path, so it gets the same floor `init` uses.
func TestRejectsShortSecret(t *testing.T) {
	dir := t.TempDir()
	err := upsertClient(filepath.Join(dir, "clients.conf"), clientSpec{Name: "ap-a", Address: "203.0.113.10", Secret: "short"})
	if err == nil {
		t.Fatal("short secret accepted")
	}
	if !strings.Contains(err.Error(), "16") {
		t.Fatalf("error must state the minimum length, got: %v", err)
	}
}

// The address goes into a conf file unquoted; a newline or brace would inject a
// whole new client stanza, which for RADIUS means injecting a NAS.
func TestRejectsInjectionInAddress(t *testing.T) {
	dir := t.TempDir()
	for _, bad := range []string{
		"203.0.113.10\n}\nclient evil {\n    ipaddr = 0.0.0.0/0",
		"203.0.113.10 secret",
		"",
	} {
		if err := upsertClient(filepath.Join(dir, "clients.conf"), clientSpec{Name: "ap-a", Address: bad, Secret: strings.Repeat("a", 24)}); err == nil {
			t.Fatalf("injection-bearing address accepted: %q", bad)
		}
	}
}

func TestRejectsInjectionInName(t *testing.T) {
	dir := t.TempDir()
	if err := upsertClient(filepath.Join(dir, "clients.conf"), clientSpec{
		Name: "ap-a {\n    ipaddr = 0.0.0.0/0\n}\nclient evil", Address: "203.0.113.10", Secret: strings.Repeat("a", 24),
	}); err == nil {
		t.Fatal("injection-bearing client name accepted")
	}
}

// Same gate as init: the placeholder must never reach a live config.
func TestRejectsPlaceholderSecret(t *testing.T) {
	dir := t.TempDir()
	if err := upsertClient(filepath.Join(dir, "clients.conf"), clientSpec{Name: "ap-a", Address: "203.0.113.10", Secret: "tollgate"}); err == nil {
		t.Fatal("placeholder secret accepted")
	}
}
