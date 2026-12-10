package cashu

import "strings"

// AcceptedUnits is the explicit allowlist of token units this codebase will
// price in seconds. Only sat is meaningful: RateSecPerSat (and the SSH path's
// equivalents) convert sats to seconds, so any other unit — the OCPI path
// mints --unit eur — would be silently reinterpreted as sats and grant badly
// wrong access time.
//
// Entries must be lowercase, since lookup lowercases its input.
var AcceptedUnits = []string{"sat"}

// IsAcceptedUnit reports whether unit may be priced in seconds. Matching is
// case-insensitive because mints are inconsistent about unit casing.
func IsAcceptedUnit(unit string) bool {
	u := strings.ToLower(strings.TrimSpace(unit))
	for _, allowed := range AcceptedUnits {
		if u == allowed {
			return true
		}
	}
	return false
}

// AcceptedUnitsList renders the allowlist for operator-facing messages.
func AcceptedUnitsList() string {
	return strings.Join(AcceptedUnits, ", ")
}
