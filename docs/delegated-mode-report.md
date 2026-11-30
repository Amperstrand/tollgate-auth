# Delegated mode: a contract that exists on neither side

**Status: report only. Nothing in `internal/sessiond` is changed by this document.**

`tollgate-auth` ships a "delegated" auth mode that is meant to hand session
decisions to a TollGate router. Measured against the actual router backend, three
of its four calls cannot work, and the fourth works only by accident of routing.
This document states what is broken, what would work, and why the decision belongs
to a maintainer rather than to a patch.

## Why this is not a small fix

Delegated mode is not a shim over a stable API. It encodes an assumption the
backend deliberately rejects: that a caller may assert which device a grant is
for. The backend resolved that question the other way on purpose, wrote the
reasoning into the source, and pinned the behaviour with a wire contract test.
Re-enabling delegated mode therefore means either the router changes its security
model or this repo changes what it claims to do — not a refactor.

## What delegated mode calls

From `internal/sessiond/client.go`:

| Call | Route | Body / header |
|---|---|---|
| `Bootstrap` (:47) | `POST /` | token as text body + `X-TollGate-MAC` |
| `GetSession` (:172) | `GET /v1/sessions/{mac}` | — |
| `ReportUsage` (:203) | `POST /v1/sessions/{mac}/usage` | JSON + `X-API-Key` |
| `GetUsage` (:121) | `GET /usage` | — |

## Finding 1 — the asserted MAC is ignored, and that is deliberate

The router binds every grant to the **socket-observed** client address. A MAC in a
request header is treated as a claim, not an instruction.

The backend documents this as a wire contract rather than an implementation
detail (`tollgate-module-basic-go/src/main.go:875-900`):

```
X-TollGate-Client-MAC:         the socket-resolved, canonical address
X-TollGate-Mac-Claim-Ignored:  the asserted address that was NOT honoured
```

> "Ignored" must not mean "silently ignored". A tool that posts a token "for" a
> MAC it is not itself using used to get a false negative — "the gate never
> opened", with nothing on the wire to explain it — because the grant went to the
> socket.

A contract test pins it (`src/client_identity_contract_test.go:32-45`).

**Consequence for this repo:** when `tollgate-auth` is pointed at a real router,
`Bootstrap` receives `Access-Accept` for whatever address the *server* connected
from — not the guest. In a hosted deployment that is the difference between
billing the right customer and billing a random one.

## Finding 2 — two of the three routes do not exist

Verified against `tollgate-module-basic-go` at `d90c2424`:

```
$ git grep -c 'v1/sessions' -- '*.go'
(zero matches)
```

The router's mux registers `/`, `/whoami`, `/ln-invoice`, `/balance`, `/usage`,
`/session-state`, `/session/ticket`, `/session/rebind`, `/identity`,
`/identity/reveal-seed` (`src/main.go:1801-1882`). There is no `/v1/sessions/{mac}`
and no `/v1/sessions/{mac}/usage`.

So `GetSession` and `ReportUsage` can only ever return 404. Usage reporting — the
thing that makes per-second billing possible — was never wired to a live route.

## Finding 3 — `GetUsage` resolves to the wrong handler

`GET /usage` **does** exist, but it is the router's own usage endpoint, not a
per-MAC query. A `GET /usage` from `tollgate-auth` reaches a handler written for a
different question. That is the worst of the three: it returns 200 with data that
looks plausible, so it fails quietly instead of loudly.

## What a working contract looks like

The router already exposes everything needed; delegated mode is calling the wrong
things. A version that could work:

1. **Identity comes back, it is never asserted.** Read `X-TollGate-Client-MAC` from
   the response, or the `device-identifier` tag on the kind-1022 session event.
   `Bootstrap` should return that address and the caller should record *that*,
   not the MAC it asked for. Removing `X-TollGate-MAC` from the request would also
   be correct and clearer — sending a header the peer is documented to ignore is
   how the false-negative above got built in the first place.
2. **Query state through routes that exist.** For remaining session time the
   candidates are `/session-state` or the kind-1022 event from `Bootstrap`. Either
   is a real route with real semantics; `/v1/sessions/{mac}` is not.
3. **Report usage through the router's own accounting.** There is no ingest route
   for an external `ReportUsage` today. Either the router grows one, or the
   server stops pretending it can push usage and derives duration from the token
   it sold.
4. **Make the mode fail loudly when it cannot work.** A doctor-style preflight —
   probe each route once and refuse to start delegated mode if any returns 404 —
   would have turned every failure in this document into a startup error.

## Recommendation

**Delete the claims, keep the code, gate the mode.**

Deleting the package would destroy the only record of a contract someone
attempted, and the intent (router as authority) is defensible. But shipping it as
a selectable mode that silently grants the wrong identity is worse than either
alternative, because the operator has no way to tell.

Concretely, in this order:

1. **`TOLLGATE_AUTH_MODE=delegated` should refuse to start** unless a preflight
   passes. Right now it starts, answers, and misattributes.
2. **`Bootstrap` should record `X-TollGate-Client-MAC`** rather than the asserted
   MAC, so the grant and the record agree.
3. **Remove `GetSession`/`ReportUsage`** or leave them returning an explicit
   "not implemented against this backend" error. A 404 dressed as a network
   failure is the worst outcome available.
4. Only then, if hosted mode is wanted, define the usage-ingest route on the
   router side first — with its own contract test, in the repo that owns the
   socket identity.

**Nothing has been changed here.** The order above spans two repositories and one
security decision; it is not a patch, and it should not be smuggled into a
fund-path PR.

## Evidence

- `internal/sessiond/client.go:47,121,172,203` — the four calls
- `tollgate-module-basic-go/src/main.go:875-900` — the identity contract and its rationale
- `tollgate-module-basic-go/src/main.go:1801-1882` — the registered routes
- `tollgate-module-basic-go/src/client_identity_contract_test.go:32-45` — the pinned wire contract
- `tollgate-module-basic-go` at `d90c2424`; `git grep -c 'v1/sessions' -- '*.go'` → 0
