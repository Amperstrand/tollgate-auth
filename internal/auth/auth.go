// Package auth contains the shared authentication pipeline used by both
// the FreeRADIUS exec binary (cmd/tollgate-auth-radius) and the persistent
// daemon (cmd/tollgate-daemon).
//
// The pipeline is transport-agnostic: callers populate a Dependencies struct,
// call ProcessAuth, and receive an AuthResult. No os.Exit, no stdout output.
package auth

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"tollgate-auth/internal/cashu"
	"tollgate-auth/internal/config"
	"tollgate-auth/internal/fakeverity"
	"tollgate-auth/internal/ledger"
	"tollgate-auth/internal/radius"
	"tollgate-auth/internal/radiusauth"
	"tollgate-auth/internal/redact"
)

// Rate constants.
const (
	RateSecPerSat    = 10 // RADIUS-only: legacy seconds-per-sat for captive portal timeout. OCPI charger computes time from kWh.
	LNURLWDefaultSec = 600
)

// Allowed test mints: the canonical testtoken.TestMint (.space) and
// testnut.cashu.exchange seen in session records. Was `.*` (issue #25);
// operators widen via TOLLGATE_TEST_MINT_PATTERN.
const defaultTestMintPattern = `^https://testnut\.cashu\.(space|exchange)/?$`

var TestMintPattern = compileTestMintPattern(config.GetEnv("TOLLGATE_TEST_MINT_PATTERN", defaultTestMintPattern))

// Invalid operator regex falls back to the anchored default, never to
// a permissive match (fail closed).
func compileTestMintPattern(expr string) *regexp.Regexp {
	re, err := regexp.Compile(expr)
	if err != nil {
		log.Printf("auth: TOLLGATE_TEST_MINT_PATTERN %q is not a valid regex (%v); using the default test-mint allowlist", expr, err)
		return regexp.MustCompile(defaultTestMintPattern)
	}
	return re
}

var (
	MacPattern = regexp.MustCompile(`^[0-9a-fA-F:\-\.]*$`)
)

// AuthResult holds the outcome of processing a RADIUS auth request.
type AuthResult struct {
	Accept         bool
	ReplyMessage   string
	SessionTimeout int
	AcctInterval   int
	Class          string
	LogMessage     string
	CreditAmount   int
	Unit           string
	MintURL        string
	TokenHash      string
	PayType        string
}

// Dependencies holds all injectable dependencies for auth processing.
type Dependencies struct {
	Sessions     *SessionStore
	Verifier     fakeverity.Verifier
	Bootstrapper fakeverity.Bootstrapper
	OperatorID   string
	HMACKey      []byte
	AuthMode     string // "local" or "delegated"
	SessiondURL  string
	Ledger       *ledger.Ledger
	// Journal, when set, records a durable intent BEFORE any money moves so a
	// crash between the mint call and the reply is reconcilable instead of lost.
	// Optional: an unset Journal leaves behaviour unchanged.
	Journal *cashu.Journal
}

// SessionRecord tracks a single RADIUS session.
type SessionRecord struct {
	MAC      string                 `json:"mac"`
	Token    string                 `json:"token_hash"`
	Guest    string                 `json:"guest"`
	Mint     string                 `json:"mint"`
	Amount   int                    `json:"amount"`
	Unit     string                 `json:"unit"`
	Started  time.Time              `json:"started"`
	Duration int                    `json:"duration"` // seconds
	Source   string                 `json:"source"`   // "username" or "password"
	PayType  radiusauth.PaymentType `json:"pay_type"` // "cashu" or "lnurlw"
	Class    string                 `json:"class"`
}

// SessionStore tracks active sessions by MAC address.
// When a phone reconnects (sleep/wake), we skip token validation
// if the session is still within its paid time window.
// Safe for concurrent use.
type SessionStore struct {
	Dir string
	mu  sync.RWMutex
}

func (s *SessionStore) Path(mac string) string {
	clean, ok := radiusauth.SanitizeMAC(mac)
	if !ok {
		clean = cashu.TokenHash(mac)[:16]
	}
	return filepath.Join(s.Dir, clean+".json")
}

func (s *SessionStore) Get(mac string) (*SessionRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	data, err := os.ReadFile(s.Path(mac))
	if err != nil {
		return nil, false
	}
	var rec SessionRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, false
	}
	return &rec, true
}

func (s *SessionStore) IsActive(rec *SessionRecord) bool {
	deadline := rec.Started.Add(time.Duration(rec.Duration) * time.Second)
	return time.Now().Before(deadline)
}

func (s *SessionStore) Save(rec *SessionRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	// A first-ever save into a directory that does not exist must work: callers
	// legitimately point Dir at a subdirectory of a fresh temp root.
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return err
	}
	return os.WriteFile(s.Path(rec.MAC), data, 0600)
}

func (s *SessionStore) Remove(mac string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	os.Remove(s.Path(mac))
}

// Cleanup removes expired session files. Called probabilistically to avoid
// overhead on every invocation (~5% of requests trigger cleanup).
func (s *SessionStore) Cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return
	}
	now := time.Now()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(s.Dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var rec SessionRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			os.Remove(path)
			continue
		}
		deadline := rec.Started.Add(time.Duration(rec.Duration) * time.Second)
		if now.After(deadline.Add(time.Hour)) {
			os.Remove(path)
		}
	}
}

// IsTestMint checks if a mint URL matches the allowed test mint pattern.
func IsTestMint(mintURL string) bool {
	return TestMintPattern.MatchString(mintURL)
}

// EmitClass creates an HMAC-signed Class attribute string.
// The Class attribute ties the session to the operator for accounting (RFC 2865 §5.5).
func EmitClass(operatorID, sessionID, tokenHash string, hmacKey []byte) string {
	sc := radius.NewSessionClass(operatorID, sessionID, tokenHash)
	signed, err := sc.HMACSign(hmacKey)
	if err != nil {
		return ""
	}
	return signed
}

func sanitizeLogField(s string) string {
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	for _, c := range s {
		if c < 0x20 || c == 0x7f {
			return "[contains control chars]"
		}
	}
	return s
}

// ProcessAuth contains all auth logic.
// Returns AuthResult instead of calling os.Exit or printing to stdout.
// This is the unified entry point used by both the exec binary and the daemon.
func ProcessAuth(deps *Dependencies, username, mac, password, clearTextPw, nasID, clientIP string) AuthResult {
	if strings.HasPrefix(nasID, "npub1") && len(nasID) == 63 {
		log.Printf("Operator AP npub from NAS-Identifier: %s", sanitizeLogField(nasID))
	}

	if !MacPattern.MatchString(mac) {
		return AuthResult{
			Accept:       false,
			ReplyMessage: "Rejected: invalid session identifier",
			LogMessage:   fmt.Sprintf("Reject: invalid MAC format: %q", redact.LogSafe(redact.Truncate(mac, 32))),
		}
	}

	sessionID := mac
	if sessionID == "" {
		sessionID = "user:" + username
	}

	if deps.AuthMode != "delegated" {
		if rec, found := deps.Sessions.Get(sessionID); found {
			if deps.Sessions.IsActive(rec) {
				remaining := time.Until(rec.Started.Add(time.Duration(rec.Duration) * time.Second))
				return AuthResult{
					Accept:         true,
					ReplyMessage:   fmt.Sprintf("Session resumed: %dm remaining (type=%s, amount=%d %s)", int(remaining.Minutes()), rec.PayType, rec.Amount, rec.Unit),
					SessionTimeout: max(1, int(remaining.Seconds())),
					AcctInterval:   60,
					Class:          rec.Class,
					LogMessage:     fmt.Sprintf("Reconnection: session=%s active (%dm remaining), accepting", sessionID, int(remaining.Minutes())),
					CreditAmount:   rec.Amount,
					Unit:           rec.Unit,
					MintURL:        rec.Mint,
					TokenHash:      rec.Token,
					PayType:        string(rec.PayType),
				}
			}
			deps.Sessions.Remove(sessionID)
		}
	}

	cred, found := radiusauth.ExtractPayment(username, password, clearTextPw)

	if deps.AuthMode == "delegated" && !found {
		return AuthResult{
			Accept:       false,
			ReplyMessage: "Rejected: no valid payment credential found",
			LogMessage:   fmt.Sprintf("Reject: no payment credential and no active session (delegated, mac=%s)", sessionID),
		}
	}

	if !found {
		return AuthResult{
			Accept:       false,
			ReplyMessage: "Rejected: no valid payment credential found",
			LogMessage:   fmt.Sprintf("Reject: no payment credential found in username or password (user=%q)", redact.LogSafe(redact.Truncate(username, 32))),
		}
	}

	switch cred.Type {
	case radiusauth.PaymentCashu:
		if deps.AuthMode == "delegated" {
			return processCashuDelegated(deps, cred, sessionID)
		}
		return processCashu(deps, cred, sessionID)
	case radiusauth.PaymentLNURLW:
		return processLNURLw(deps, cred, sessionID)
	}

	return AuthResult{
		Accept:       false,
		ReplyMessage: "Rejected: unknown payment type",
		LogMessage:   "Reject: unknown payment type",
	}
}

func processCashu(deps *Dependencies, cred radiusauth.PaymentCredential, sessionID string) AuthResult {
	tokenData, err := deps.Verifier.Decode(cred.Value)
	if err != nil {
		return AuthResult{Accept: false, ReplyMessage: "Rejected: invalid Cashu token format",
			LogMessage: fmt.Sprintf("Reject: cashu decode failed (%s): %v", cred.Source, err)}
	}

	thash := cashu.TokenHash(cred.Value)

	if tokenData.Amount <= 0 {
		return AuthResult{Accept: false, ReplyMessage: "Rejected: token has zero value",
			LogMessage: fmt.Sprintf("Reject: zero or negative amount (%d)", tokenData.Amount)}
	}

	if !IsTestMint(tokenData.Mint) {
		return AuthResult{Accept: false, ReplyMessage: fmt.Sprintf("Rejected: mint '%s' is not allowed", tokenData.Mint),
			LogMessage: fmt.Sprintf("Reject: mint not allowed (%s)", tokenData.Mint)}
	}

	state, stateMsg := deps.Verifier.CheckState(tokenData)

	switch state {
	case cashu.StateUnspent:
		// Persist the intent BEFORE the money moves. A crash between this call
		// and the reply is then reconcilable: the record is on disk as pending,
		// and an operator (or a restart pass) can ask the mint and decide.
		// Without it, such a crash is indistinguishable from a token that was
		// never presented.
		var intent *cashu.Intent
		if deps.Journal != nil {
			intent, _ = deps.Journal.Begin(cashu.BeginIntent{
				MAC:        sessionID,
				MintURL:    tokenData.Mint,
				AmountSats: int64(tokenData.Amount),
				Unit:       tokenData.Unit,
				Token:      cred.Value,
			})
		}

		if err := deps.Verifier.Redeem(cred.Value); err != nil {
			if cashu.IsUnconfirmedRedemption(err) {
				// Funds MAY have moved. Leave the intent PENDING: that is the
				// honest state, and it is what an operator reconciles against.
				// Never invite a retry — the mint would refuse it as a replay.
				return AuthResult{Accept: false,
					ReplyMessage: "Rejected: payment could not be confirmed, do not retry — contact the operator",
					LogMessage: fmt.Sprintf("RECONCILE REQUIRED: session=%s source=%s intent=%s reason=%s",
						sessionID, cred.Source, intentRef(intent), err)}
			}
			// Anything else is a clean refusal: stable evidence the mint did not
			// take the note, so the customer keeps their token and may retry.
			if deps.Journal != nil && intent != nil {
				_ = deps.Journal.Resolve(intent.Reference, cashu.IntentAbandoned, err.Error())
			}
			return AuthResult{Accept: false, ReplyMessage: "Rejected: payment processing failed, please try again",
				LogMessage: fmt.Sprintf("Reject: redemption failed (%s): %v", cred.Source, err)}
		}
		seconds := tokenData.Amount * RateSecPerSat
		minutes := seconds / 60
		classStr := EmitClass(deps.OperatorID, sessionID, thash[:32], deps.HMACKey)
		rec := &SessionRecord{MAC: sessionID, Token: thash, Guest: "radius-" + thash[:16],
			Mint: tokenData.Mint, Amount: tokenData.Amount, Unit: tokenData.Unit,
			Started: time.Now(), Duration: seconds, Source: cred.Source,
			PayType: radiusauth.PaymentCashu, Class: classStr}
		if err := deps.Sessions.Save(rec); err != nil {
			// The money has moved but the session could not be persisted. Do not
			// grant access we cannot record, and leave the intent pending so the
			// value is not lost: this is an owed grant, not a failure.
			if deps.Journal != nil && intent != nil {
				_ = deps.Journal.Resolve(intent.Reference, cashu.IntentOwed,
					"session could not be persisted: "+err.Error())
			}
			return AuthResult{Accept: false,
				ReplyMessage: "Rejected: payment received but the session could not be created — contact the operator",
				LogMessage:   fmt.Sprintf("OWED GRANT: session=%s amount=%d %s could not be persisted: %v", sessionID, tokenData.Amount, tokenData.Unit, err)}
		}
		if deps.Journal != nil && intent != nil {
			_ = deps.Journal.Resolve(intent.Reference, cashu.IntentGranted, "session granted")
		}
		return AuthResult{Accept: true,
			ReplyMessage:   fmt.Sprintf("Valid Cashu token: %d %s = %dm access from %s", tokenData.Amount, tokenData.Unit, minutes, tokenData.Mint),
			SessionTimeout: seconds, AcctInterval: 60, Class: classStr,
			LogMessage: fmt.Sprintf("Accept: session=%s type=cashu amount=%d %s duration=%ds mint=%s source=%s",
				sessionID, tokenData.Amount, tokenData.Unit, seconds, tokenData.Mint, cred.Source),
			CreditAmount: tokenData.Amount, Unit: tokenData.Unit, MintURL: tokenData.Mint,
			TokenHash: thash, PayType: string(radiusauth.PaymentCashu)}

	case cashu.StateSpent:
		if rec, found := deps.Sessions.Get(sessionID); found && deps.Sessions.IsActive(rec) {
			remaining := time.Until(rec.Started.Add(time.Duration(rec.Duration) * time.Second))
			return AuthResult{Accept: true,
				ReplyMessage:   fmt.Sprintf("Session resumed: %dm remaining", int(remaining.Minutes())),
				SessionTimeout: max(1, int(remaining.Seconds())), AcctInterval: 60, Class: rec.Class,
				LogMessage:   fmt.Sprintf("Reconnect: session=%s (%ds remaining)", sessionID, max(1, int(remaining.Seconds()))),
				CreditAmount: rec.Amount, Unit: rec.Unit, MintURL: rec.Mint,
				TokenHash: rec.Token, PayType: string(rec.PayType)}
		}
		return AuthResult{Accept: false, ReplyMessage: "Rejected: token already spent",
			LogMessage: fmt.Sprintf("Reject: token spent at mint, no active session for %s", sessionID)}

	case cashu.StatePending:
		return AuthResult{Accept: false,
			ReplyMessage: "Rejected: token is being processed, please try again in a few seconds",
			LogMessage:   fmt.Sprintf("Reject: token %s pending at mint", thash[:16])}

	default:
		return AuthResult{Accept: false, ReplyMessage: fmt.Sprintf("Rejected: cannot verify token state - %s", stateMsg),
			LogMessage: fmt.Sprintf("Reject: cannot determine token state (%s): %s", thash[:16], stateMsg)}
	}
}

func processLNURLw(deps *Dependencies, cred radiusauth.PaymentCredential, sessionID string) AuthResult {
	return AuthResult{Accept: false,
		ReplyMessage: "Rejected: LNURLw demo codes are disabled. Use a Cashu token instead.",
		LogMessage:   "Reject: LNURLw disabled"}
}

func processCashuDelegated(deps *Dependencies, cred radiusauth.PaymentCredential, sessionID string) AuthResult {
	tokenData, err := deps.Verifier.Decode(cred.Value)
	if err != nil {
		return AuthResult{Accept: false, ReplyMessage: "Rejected: invalid Cashu token format",
			LogMessage: fmt.Sprintf("Reject: cashu decode failed (delegated, %s): %v", cred.Source, err)}
	}

	thash := cashu.TokenHash(cred.Value)

	if tokenData.Amount <= 0 {
		return AuthResult{Accept: false, ReplyMessage: "Rejected: token has zero value",
			LogMessage: fmt.Sprintf("Reject: zero amount (delegated, %d)", tokenData.Amount)}
	}

	if rec, found := deps.Sessions.Get(sessionID); found && deps.Sessions.IsActive(rec) {
		remaining := time.Until(rec.Started.Add(time.Duration(rec.Duration) * time.Second))
		return AuthResult{Accept: true,
			ReplyMessage:   fmt.Sprintf("Session resumed: %dm remaining (delegated)", int(remaining.Minutes())),
			SessionTimeout: max(1, int(remaining.Seconds())), AcctInterval: 60, Class: rec.Class,
			LogMessage:   fmt.Sprintf("Reconnect: session=%s (delegated, %ds remaining)", sessionID, max(1, int(remaining.Seconds()))),
			CreditAmount: rec.Amount, Unit: rec.Unit, MintURL: rec.Mint,
			TokenHash: rec.Token, PayType: string(rec.PayType)}
	}

	result, err := deps.Bootstrapper.Bootstrap(cred.Value, sessionID)
	if err != nil {
		return AuthResult{Accept: false, ReplyMessage: "Rejected: delegated session failed",
			LogMessage: fmt.Sprintf("Reject: delegated bootstrap failed (%s): %v", cred.Source, err)}
	}

	seconds := int(result.AllotmentMs / 1000)
	minutes := seconds / 60
	if seconds <= 0 {
		return AuthResult{Accept: false, ReplyMessage: "Rejected: zero allotment from server",
			LogMessage: fmt.Sprintf("Reject: zero allotment for session=%s", sessionID)}
	}

	classStr := EmitClass(deps.OperatorID, sessionID, thash[:32], deps.HMACKey)
	displayAmount := minutes
	if result.CreditAmount > 0 {
		displayAmount = int(result.CreditAmount)
	}
	rec := &SessionRecord{MAC: sessionID, Token: thash, Guest: "radius-delegated-" + thash[:16],
		Mint: tokenData.Mint, Amount: displayAmount, Unit: tokenData.Unit,
		Started: time.Now(), Duration: seconds, Source: cred.Source,
		PayType: radiusauth.PaymentCashu, Class: classStr}
	deps.Sessions.Save(rec)

	replyMsg := fmt.Sprintf("Valid Cashu token: %dm access (delegated)", minutes)
	if result.CreditAmount > 0 {
		replyMsg = fmt.Sprintf("Valid Cashu token: %d %s = %dm access (delegated, rate=%ds/sat)",
			result.CreditAmount, tokenData.Unit, minutes, result.EffectiveRateSecPerSat)
	}

	return AuthResult{Accept: true, ReplyMessage: replyMsg,
		SessionTimeout: seconds, AcctInterval: 60, Class: classStr,
		LogMessage: fmt.Sprintf("Accept: session=%s type=delegated duration=%ds sats=%d source=%s",
			sessionID, seconds, result.CreditAmount, cred.Source),
		CreditAmount: displayAmount, Unit: tokenData.Unit, MintURL: "delegated",
		TokenHash: thash, PayType: string(radiusauth.PaymentCashu)}
}

// intentRef returns the journal reference for logging, or "-" when no journal is
// configured. Never logs the token itself.
func intentRef(i *cashu.Intent) string {
	if i == nil {
		return "-"
	}
	return i.Reference
}
