// Package radiusauth extracts payment credentials (Cashu tokens, LNURLw codes)
// from RADIUS username, password, and cleartext-password fields.
//
// This package performs only string matching and validation — no network calls,
// no token decoding, no mint verification. It is purely about detecting which
// field contains a payment credential and what type it is.
package radiusauth

import (
	"regexp"
	"strings"

	"tollgate-auth/internal/cashu"
)

// PaymentType identifies the kind of payment credential.
type PaymentType string

const (
	PaymentCashu  PaymentType = "cashu"
	PaymentLNURLW PaymentType = "lnurlw"
)

// PaymentCredential holds an extracted payment string and its type.
type PaymentCredential struct {
	Value  string
	Source string // "username", "password", "cleartext-password", "split-password+username", "split-cleartext+username"
	Type   PaymentType
}

// Constants for input validation and split-token detection.
const (
	// TokenSplitLen is the TARGET password length when splitting a Cashu DLEQ
	// token across the RADIUS password and User-Name attributes.
	//
	// It is a target, not an exact length. See SplitToken: a split must land on a
	// base64 quantum boundary, so the actual password length is adjusted to the
	// nearest valid boundary at or below this value.
	//
	// 200 was previously treated as exact and that is arithmetically impossible
	// for a "cashuB"-prefixed token: 200-6 = 194, and 194%4 == 2, so the password
	// ends mid-quantum and is not decodable base64 on its own.
	TokenSplitLen = 200

	// cashuTokenPrefixLen is len("cashuB") — the ASCII prefix ahead of the
	// base64 payload. Split boundaries must be aligned relative to this.
	cashuTokenPrefixLen = 6

	// base64Quantum is the number of base64 chars per 3 decoded bytes.
	base64Quantum = 4

	// radAttrMaxLen is the RFC 2865 limit for a RADIUS string attribute
	// (User-Name, User-Password). A split half exceeding this cannot be
	// carried in one attribute.
	radAttrMaxLen = 253

	// MaxInputLen is the maximum allowed length for username/password fields
	// to prevent abuse.
	MaxInputLen = 8192
)

// isSplitHead reports whether s can be the password half of a split Cashu token.
//
// Deliberately structural rather than an exact length: the split point depends on
// the token's total length and must land on a base64 quantum boundary, so pinning
// one number rejects every token whose length differs. The head must carry a Cashu
// prefix, be long enough to be a meaningful portion of a DLEQ token, and leave room
// for a non-empty tail (checked by the caller, which owns the username half).
//
// The lower bound is the shortest head that can still hold a real payload; below
// this the "split" is far more likely to be a truncated or corrupt single-field
// value, which should fall through to the standalone branches and be rejected there
// with an accurate message.
func isSplitHead(s string) bool {
	if !IsCashuToken(s) {
		return false
	}
	// Must fit a RADIUS string attribute.
	if len(s) > radAttrMaxLen {
		return false
	}
	// A DLEQ token carries ~180+ bytes of proofs; a head shorter than half the
	// attribute budget cannot be the majority of a real token.
	if len(s) < TokenSplitLen/2 {
		return false
	}
	// Decisive test: a genuine head is a TRUNCATED token, so it must fail to
	// decode on its own. Without this, a complete token in the password field
	// plus any base64url User-Name (a MAC, an identity, a session id) is
	// misread as a split: the pair is concatenated and the trailing username is
	// silently appended to the token, producing a corrupt value. That is exactly
	// what a live run did before this check existed.
	//
	// Decoding is pure — no network, no keyset lookup — so this is cheap.
	if _, err := cashu.DecodeToken(s); err == nil {
		return false // a complete token: not a split head
	}
	return true
}

// SplitToken splits a Cashu token into (password, username) halves such that
// password+username == token, each half fits a RADIUS string attribute, and the
// password half is itself valid base64 after its "cashuB" prefix.
//
// Why this exists: the split convention was duplicated in two places that each
// assumed 200 bytes — scripts/mint-testnut.js and the len(password)==TokenSplitLen
// guard in ExtractPayment. Neither accounted for base64 quantum alignment, so a
// real 366-byte token produced a password that failed to decode:
//
//	Reject: cashu decode failed (split-cleartext+username):
//	  V4 base64 decode error: illegal base64 data at input byte 196
//
// and splitting on a valid boundary instead made ExtractPayment ignore the pair
// entirely, because it demanded exactly 200. Both paths are closed.
//
// The password keeps as much of the payload as fits: the largest length L such
// that (L - 6) is a multiple of 4, L <= target, L <= radAttrMaxLen, and the
// remainder also fits radAttrMaxLen. Falls back to a 50/50 split for tokens too
// large for that shape, so the halves stay attribute-legal.
func SplitToken(token string, target int) (password, username string) {
	if target <= 0 || target > radAttrMaxLen {
		target = TokenSplitLen
	}
	prefix := 0
	if IsCashuToken(token) {
		prefix = cashuTokenPrefixLen
	}

	// Every cut must satisfy BOTH attribute limits, so the feasible window is
	// [len(token)-radAttrMaxLen, radAttrMaxLen]. Searching downward from the
	// target alone is not enough: for a 454-byte token the window starts at 201,
	// and 201-6=195 is not a multiple of 4, so the search exhausts and the tail
	// overflows to 254 — one octet over the limit, which FreeRADIUS drops.
	// Prefer the aligned point closest to the target.
	lo := len(token) - radAttrMaxLen
	if lo < prefix+base64Quantum {
		lo = prefix + base64Quantum
	}
	hi := radAttrMaxLen
	if hi > len(token)-1 {
		hi = len(token) - 1
	}
	best := -1
	bestDist := len(token) + 1
	for l := lo; l <= hi; l++ {
		if (l-prefix)%base64Quantum != 0 {
			continue
		}
		d := l - target
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			bestDist = d
			best = l
		}
	}
	if best < 0 {
		// No aligned point fits; keep the halves attribute-legal even if the
		// password is not self-decodable. A rejected token is better than an
		// oversized attribute FreeRADIUS silently drops.
		best = target
		if len(token)-best > radAttrMaxLen {
			best = len(token) - radAttrMaxLen
		}
		if best < 0 {
			best = len(token) / 2
		}
	}
	if best > len(token) {
		best = len(token)
	}
	return token[:best], token[best:]
}

// macPattern validates Calling-Station-Id: hex digits, colons, dashes, dots, or empty.
var macPattern = regexp.MustCompile(`^[0-9a-fA-F:\-\.]*$`)

// base64urlPattern matches the tail portion of a split Cashu token in the
// username field.
//
// The trailing '=*' is required: cdk-cli emits standard base64, so a 178-byte
// tail routinely ends in '=' or '=='. The earlier pattern ^[A-Za-z0-9_-]+$
// rejected padding, so the split only reassembled when the tail happened to have
// none — real tokens ending in '=' were rejected as "no valid payment credential
// found". Observed live against FreeRADIUS with a tail of "...qGW2vsg=".
var base64urlPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+=*$`)

// SanitizeMAC strips separators and validates MAC address format.
// Returns the clean hex-only MAC and whether it's valid.
// Rejects path traversal attempts (e.g. "../").
func SanitizeMAC(mac string) (string, bool) {
	if !macPattern.MatchString(mac) {
		return "", false
	}
	clean := strings.ToLower(mac)
	clean = strings.ReplaceAll(clean, ":", "")
	clean = strings.ReplaceAll(clean, "-", "")
	return clean, true
}

// IsCashuToken checks if a string starts with a Cashu token prefix (cashuA or cashuB).
// Used for quick prefix checks before full validation.
func IsCashuToken(s string) bool {
	return strings.HasPrefix(s, "cashuA") || strings.HasPrefix(s, "cashuB")
}

// IsValidCashuToken validates that a string looks like a real Cashu token.
// Cashu V3 tokens: cashuA + base64url characters
// Cashu V4 tokens: cashuB + base64url characters
// No shell metacharacters, no control chars, no whitespace.
func IsValidCashuToken(s string) bool {
	if len(s) < 10 {
		return false
	}
	if !strings.HasPrefix(s, "cashuA") && !strings.HasPrefix(s, "cashuB") {
		return false
	}
	// After prefix: only base64url chars (A-Z, a-z, 0-9, -, _)
	for _, c := range s[6:] {
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '=') {
			return false
		}
	}
	return true
}

// IsLNURLw checks if a string starts with an LNURL-withdraw prefix.
// Used for quick prefix checks before full validation.
func IsLNURLw(s string) bool {
	if len(s) < 10 {
		return false
	}
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "lnurlw")
}

// IsValidLNURLw validates that a string looks like a real LNURL-withdraw code.
// LNURLw is bech32 encoded: alphanumeric only (A-Za-z0-9).
func IsValidLNURLw(s string) bool {
	if len(s) < 10 {
		return false
	}
	lower := strings.ToLower(s)
	if !strings.HasPrefix(lower, "lnurlw") {
		return false
	}
	for _, c := range s {
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// IsBase64url checks whether a string contains only base64url characters.
func IsBase64url(s string) bool {
	return len(s) > 0 && base64urlPattern.MatchString(s)
}

// sanitizeInput rejects strings containing shell metacharacters or control chars.
// Rejects: ' \ ; ` $ ( ) | & > < \n \r \0 and strings exceeding MaxInputLen.
func sanitizeInput(s string) bool {
	if len(s) > MaxInputLen {
		return false
	}
	return !strings.ContainsAny(s, "'\\;`$()|&><\n\r\x00")
}

// ExtractPayment finds a payment credential (Cashu token or LNURLw) in username or password.
//
// Detection order:
//  1. Full token in username (cashuA/B prefix in username field)
//  2. LNURLw in username
//  3. LNURLw in password
//  4. LNURLw in cleartext-password
//  5. Split token (password == TokenSplitLen starts with cashuB, username is base64url tail)
//  6. Split token via cleartext-password + username
//  7. Full token in password (cashuA/B prefix, must be > TokenSplitLen)
//  8. Full token in cleartext-password
//
// The length guard on step 5 prevents misinterpreting a valid 230-byte no-DLEQ token
// (which starts with "cashuB" just like a split password) as a split. Split passwords
// are always exactly TokenSplitLen bytes by construction in the mint script.
func ExtractPayment(username, password, clearTextPw string) (PaymentCredential, bool) {
	// Full token in username
	if IsValidCashuToken(username) {
		return PaymentCredential{Value: username, Source: "username", Type: PaymentCashu}, true
	}
	if IsValidLNURLw(username) {
		return PaymentCredential{Value: username, Source: "username", Type: PaymentLNURLW}, true
	}
	if IsValidLNURLw(password) {
		return PaymentCredential{Value: password, Source: "password", Type: PaymentLNURLW}, true
	}
	if IsValidLNURLw(clearTextPw) {
		return PaymentCredential{Value: clearTextPw, Source: "cleartext-password", Type: PaymentLNURLW}, true
	}
	// Split token: password is the head of a Cashu token and username is the
	// base64url tail. Recognised by STRUCTURE, not by an exact byte count.
	//
	// This used to require len(password) == TokenSplitLen (200) exactly. That is
	// arithmetically impossible for a "cashuB" token: 200-6 = 194 and 194%4 == 2,
	// so such a password ends mid-base64-quantum and cannot decode. And any
	// aligned length (198, 202, ...) was rejected by the == guard, falling
	// through to the standalone-password branch and failing with
	// "V4 CBOR decode error: unexpected EOF".
	//
	// Accept the whole plausible range instead: the head must start with a Cashu
	// prefix, be long enough to be a real split of a DLEQ token, and the tail must
	// be base64url-only and reassemble under MaxInputLen.
	if isSplitHead(password) && IsBase64url(username) && !IsCashuToken(username) && !IsLNURLw(username) {
		fullToken := password + username
		if len(fullToken) <= MaxInputLen && sanitizeInput(fullToken) {
			return PaymentCredential{Value: fullToken, Source: "split-password+username", Type: PaymentCashu}, true
		}
	}
	if isSplitHead(clearTextPw) && IsBase64url(username) && !IsCashuToken(username) && !IsLNURLw(username) {
		fullToken := clearTextPw + username
		if len(fullToken) <= MaxInputLen && sanitizeInput(fullToken) {
			return PaymentCredential{Value: fullToken, Source: "split-cleartext+username", Type: PaymentCashu}, true
		}
	}
	// Full token in password (no-DLEQ 230b or any complete token > TokenSplitLen).
	// Skip passwords that are exactly TokenSplitLen — those are split candidates
	// that failed validation above, not standalone tokens.
	if IsValidCashuToken(password) && len(password) != TokenSplitLen {
		return PaymentCredential{Value: password, Source: "password", Type: PaymentCashu}, true
	}
	if IsValidCashuToken(clearTextPw) && len(clearTextPw) != TokenSplitLen {
		return PaymentCredential{Value: clearTextPw, Source: "cleartext-password", Type: PaymentCashu}, true
	}
	return PaymentCredential{}, false
}
