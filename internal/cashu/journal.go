package cashu

// The receive journal: a durable record of every money-moving receive attempt,
// written BEFORE the cdk-cli call.
//
// The failure this exists for is narrow and expensive. cdk-cli can complete the
// swap into its own database and then die before printing a receipt. At that
// point the customer's proofs are spent, the mint will refuse any retry as a
// replay, and nothing on disk says whether the attempt was ever made. The
// operator cannot tell "never presented" from "presented, funds moved, no
// session granted" — and cannot therefore decide whether to grant access
// manually or tell the customer to keep their token.
//
// The lifecycle is the Cashu Fault Lab one (persist-before-effect; ambiguity is
// a state; definitive failure requires stable evidence; never retry blindly):
//
//	begin     — an intent is on disk before any money moves
//	granted   — a session was granted (the success path)
//	owed      — value arrived but the gate could not open; a human must decide
//	abandoned — stable evidence the mint never took the note; the customer
//	            keeps their token and may retry with it
//	pending   — everything else. Pending is the honest state for a crash, a
//	            dropped response, or an unanswered checkstate.
//
// Only `abandoned` authorises a retry with the same token. Anything still
// pending must be resolved by asking the mint (NUT-07 checkstate), never by
// retrying blindly.
//
// Tokens are bearer instruments. The files are 0600 and nothing here logs a
// token or the proof secrets.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Intent states.
const (
	IntentPending   = "pending"
	IntentGranted   = "granted"
	IntentOwed      = "owed"
	IntentAbandoned = "abandoned"
)

// referencePattern deliberately excludes path separators and dots so a
// reference can never escape the journal directory. References are derived from
// caller-influenced data in some paths, so this is a security boundary, not
// cosmetic validation.
var referencePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// BeginIntent is what the caller knows before the effect.
type BeginIntent struct {
	Reference  string
	MAC        string
	MintURL    string
	AmountSats int64
	Token      string // bearer material; never logged
	Unit       string
}

// Intent is the durable record.
type Intent struct {
	Reference      string    `json:"reference"`
	MAC            string    `json:"mac"`
	MintURL        string    `json:"mint_url"`
	AmountSats     int64     `json:"amount_sats"`
	Unit           string    `json:"unit"`
	Token          string    `json:"token_serialized,omitempty"` // bearer; file is 0600
	State          string    `json:"state"`
	ResolutionNote string    `json:"resolution_note,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	ResolvedAt     time.Time `json:"resolved_at,omitempty"`
}

// Journal is a directory of intent records, one file per reference.
type Journal struct {
	dir string
	mu  sync.Mutex
}

// OpenJournal opens (creating if needed) a journal directory.
func OpenJournal(dir string) (*Journal, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("journal dir is required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return &Journal{dir: dir}, nil
}

// NewReference mints a fresh, filesystem-safe reference.
func NewReference() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		// rand.Read on Linux does not fail in practice; fall back rather than
		// returning an empty reference, which would break the uniqueness
		// invariant the journal depends on.
		return fmt.Sprintf("ref-%d", time.Now().UnixNano())
	}
	return "ref-" + hex.EncodeToString(b[:])
}

// Begin persists a pending intent BEFORE any money moves and returns it.
//
// If the caller supplies no reference one is generated. A supplied reference
// that already exists is an error: silently overwriting an unresolved intent
// would destroy the only record of a previous attempt.
func (j *Journal) Begin(in BeginIntent) (*Intent, error) {
	if in.Reference == "" {
		in.Reference = NewReference()
	}
	if !referencePattern.MatchString(in.Reference) {
		return nil, fmt.Errorf("invalid reference %q: must match %s", in.Reference, referencePattern)
	}

	j.mu.Lock()
	defer j.mu.Unlock()

	path := j.path(in.Reference)
	if _, err := os.Stat(path); err == nil {
		return nil, fmt.Errorf("intent %q already exists; resolve it rather than overwriting the record", in.Reference)
	}

	rec := &Intent{
		Reference:  in.Reference,
		MAC:        in.MAC,
		MintURL:    in.MintURL,
		AmountSats: in.AmountSats,
		Unit:       in.Unit,
		Token:      in.Token,
		State:      IntentPending,
		CreatedAt:  time.Now().UTC(),
	}
	if err := j.writeLocked(rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// Resolve moves a pending intent to a terminal state.
func (j *Journal) Resolve(reference, state, note string) error {
	switch state {
	case IntentPending:
		return fmt.Errorf("cannot resolve to pending; that is the initial state")
	case IntentGranted, IntentOwed, IntentAbandoned:
	default:
		return fmt.Errorf("unknown state %q", state)
	}
	if !referencePattern.MatchString(reference) {
		return fmt.Errorf("invalid reference %q", reference)
	}

	j.mu.Lock()
	defer j.mu.Unlock()

	rec, err := j.getLocked(reference)
	if err != nil {
		return err
	}
	rec.State = state
	rec.ResolutionNote = note
	rec.ResolvedAt = time.Now().UTC()
	return j.writeLocked(rec)
}

// Get returns one intent.
func (j *Journal) Get(reference string) (*Intent, error) {
	if !referencePattern.MatchString(reference) {
		return nil, fmt.Errorf("invalid reference %q", reference)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.getLocked(reference)
}

// Pending returns every unresolved intent, oldest first.
func (j *Journal) Pending() ([]*Intent, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return nil, err
	}
	var out []*Intent
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		ref := strings.TrimSuffix(e.Name(), ".json")
		rec, err := j.getLocked(ref)
		if err != nil {
			// A corrupt record is not silently skipped: it is exactly the
			// record an operator most needs to see.
			return nil, fmt.Errorf("reading intent %q: %w", ref, err)
		}
		if rec.State == IntentPending {
			out = append(out, rec)
		}
	}
	// Oldest first, so an operator works through them in the order they occurred.
	for i := 1; i < len(out); i++ {
		for k := i; k > 0 && out[k].CreatedAt.Before(out[k-1].CreatedAt); k-- {
			out[k], out[k-1] = out[k-1], out[k]
		}
	}
	return out, nil
}

func (j *Journal) path(reference string) string {
	return filepath.Join(j.dir, reference+".json")
}

func (j *Journal) getLocked(reference string) (*Intent, error) {
	raw, err := os.ReadFile(j.path(reference))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("intent %q not found", reference)
		}
		return nil, err
	}
	var rec Intent
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("intent %q is corrupt: %w", reference, err)
	}
	return &rec, nil
}

// writeLocked persists via temp+fsync+rename so a crash cannot leave a partial
// record where a money-move record used to be.
func (j *Journal) writeLocked(rec *Intent) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	final := j.path(rec.Reference)
	tmp := final + ".tmp"

	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
