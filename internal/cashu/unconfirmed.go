package cashu

// Classifying a redemption error by whether funds may have moved.
//
// This exists so the journal does not have to depend on a specific error TYPE
// being exported from the redemption path. The question it answers is the one
// that decides what happens next:
//
//	unconfirmed → funds MAY have moved → leave the intent pending, never retry
//	anything else → stable evidence nothing moved → the intent is abandoned and
//	                the customer may retry with the same token
//
// The signals are the recorded behaviours of cdk-cli v0.16.0 and of the mint's
// own refusals, not guesses: see RedeemToken's output contract.

import (
	"errors"
	"strings"
)

// UnconfirmedRedemptionError marks a redemption whose ledger side-effect could
// not be established. Funds may have moved.
type UnconfirmedRedemptionError struct {
	Reason string
	Err    error
}

func (e *UnconfirmedRedemptionError) Error() string {
	return "redemption unconfirmed (funds may have moved; reconcile before retrying): " + e.Reason
}

func (e *UnconfirmedRedemptionError) Unwrap() error { return e.Err }

// IsUnconfirmedRedemption reports whether err means "we do not know whether the
// money moved".
//
// A clean refusal — the mint saying the token is already spent, or that the
// redemption failed outright — means nothing moved and MUST NOT be treated as
// unconfirmed, because that would keep an intent pending forever and tell a
// customer who can safely retry that they cannot.
func IsUnconfirmedRedemption(err error) bool {
	if err == nil {
		return false
	}
	var u *UnconfirmedRedemptionError
	if errors.As(err, &u) {
		return true
	}
	if isCleanRefusalText(err.Error()) {
		return false
	}
	// A redemption that ended without a usable outcome is unconfirmed by
	// definition: we cannot show that it did not move funds.
	return true
}

func isCleanRefusalText(s string) bool {
	s = strings.ToLower(s)
	for _, marker := range []string{
		"already spent",
		"token redemption failed",
		"invalid token",
		"token too long",
		"invalid token prefix",
		"amount disagreement",
		"mint not allowed",
		"zero",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}
