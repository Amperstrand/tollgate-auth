package auth

import (
	"os"
	"strconv"
	"strings"
)

// The seconds-per-sat rate and the LNURLw default window are PRICES. They live
// here, in one place, and every binary reads them from here.
//
// History: internal/auth, cmd/tollgate-auth-radius and cmd/tollgate-auth-ssh each
// carried their own `RateSecPerSat = 10` while cmd/tollgate-fcd used 60 and the
// README promised 60 s/sat in five places. A customer paying 8 sats therefore got
// 80 seconds where the docs promised 480 — a 6x under-delivery on every purchase,
// invisible in tests because each binary was only ever compared against itself.
const (
	// rateEnvVar overrides the seconds-per-sat rate at runtime. A price that only
	// exists in a compiled constant cannot be set by an operator on a container.
	rateEnvVar = "TOLLGATE_RATE_SEC_PER_SAT"
	// lnurlwEnvVar overrides the LNURLw provisional window.
	lnurlwEnvVar = "TOLLGATE_LNURLW_DEFAULT_SEC"

	// defaultRateSecPerSat is the documented rate: 1 sat = 1 minute.
	defaultRateSecPerSat int64 = 60
	// defaultLNURLWDefaultSec is 10 minutes — the window granted before the
	// claimed LNURLw amount is known.
	defaultLNURLWDefaultSec int64 = 600
)

// RateSecPerSat returns the seconds of access one sat buys.
//
// Bad overrides fall back to the default rather than being honoured: a "0",
// negative or unparseable value would otherwise grant a zero-length or
// negative session, which is worse than ignoring the misconfiguration.
func RateSecPerSat() int64 {
	return positiveEnvInt(rateEnvVar, defaultRateSecPerSat)
}

// LNURLWDefaultSec returns the provisional access window for an LNURLw code,
// granted before the amount is claimed.
func LNURLWDefaultSec() int64 {
	return positiveEnvInt(lnurlwEnvVar, defaultLNURLWDefaultSec)
}

func positiveEnvInt(key string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}
