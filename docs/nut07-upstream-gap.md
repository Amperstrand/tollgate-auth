# Upstream gap: gonuts `PostCheckProofState` does not validate the states array

**Status:** filed as a finding; cannot be filed as an upstream issue (see below).
**Affects:** `OpenTollGate/gonuts-tollgate` `wallet/client/client.go:381`.

## The gap

`PostCheckProofState` returns the mint's `states` array verbatim without checking
its length against the requested `Ys`.

NUT-07 requires positional alignment — `cashu/nuts/nut07/nut07.go:51`:

> The elements of the `states` array MUST be returned in the same order as the
> corresponding `Ys` checked in the request.

A mint returning **fewer** states than requested therefore leaves every caller
unable to tell which proof each state describes. Returning more is equally
unaligned.

## Reproducer

```go
srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	// Two Ys requested, one state returned.
	_ = json.NewEncoder(w).Encode(map[string]any{
		"states": []map[string]any{{"Y": "02aa", "state": "UNSPENT", "witness": nil}},
	})
}))
defer srv.Close()

req := nut07.PostCheckStateRequest{Ys: []string{"02aa", "02bb"}}
resp, err := PostCheckProofState(srv.URL, req)
```

Observed at `main`:

```
--- FAIL: TestPostCheckProofState_RejectsShortStatesArray
    PostCheckProofState accepted a short response: requested 2 Ys, got 1 states and no error
```

`err == nil` and `len(resp.States) == 1` while `len(req.Ys) == 2`.

## Why it matters

Checkstate decides whether a token is spendable. Callers pair `Ys[i]` with
`States[i]`, so a short array means that pairing is silently wrong for the tail,
or the caller indexes out of range. In a payment path the failure mode is
"treated an unknown proof as unspent" — credit granted against a token that may
already be spent.

A mint that is buggy, truncating, or impersonated all produce this shape, and
none are distinguishable from a correct answer today.

## Fix

```go
if len(stateResponse.States) != len(stateRequest.Ys) {
	return nil, fmt.Errorf("checkstate: mint returned %d states for %d Ys",
		len(stateResponse.States), len(stateRequest.Ys))
}
```

and reject unknown `state` values rather than passing them through, so a new or
misspelled state cannot be read as "not spent".

## This repo is already stricter — keep it that way

`internal/cashu/mint.go:76-95` fails closed on short responses and rejects
unknown states. That guard must not be replaced with the weaker upstream shape.

## Checked and NOT a gap

HTTP-status handling is fine: a 5xx goes through `postResult` → `ServerError`
and is never treated as a valid answer. A similar-looking gap exists one function
over, so it was worth verifying rather than assuming.

## Why this is a doc and not an issue

`OpenTollGate/gonuts-tollgate` has **issues disabled** (`gh issue create` →
"the repository has disabled issues"). Rather than drop the finding, it is
recorded here, in the repo that depends on the behaviour, with a runnable
reproducer so whoever owns that fork can act on it.
