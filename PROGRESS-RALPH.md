# Ralph loop — tollgate-auth → accessible RADIUS + conwrt NAS preset

## PHASE 2 EXIT GATE: MET (see #59)
Live, real mint (cdk-mintd 0.18.3 fakewallet), real 370-byte token, 198/172 split,
through FreeRADIUS into a real daemon:
  Reply-Message = "Valid Cashu token: 8 sat = 1m access from http://mintc:18383"
  Session-Timeout = 80 / Acct-Interim-Interval = 60 / Class = "tg1:..."
  RC=0  (Access-Accept)
Replay same token -> "Session resumed: 1m remaining" (resume, not recharge).
Caveat: driven via the shim directly, not through a live AP association.

## 15 tollgate-auth PRs, all CI-gated; conwrt #924
#40 receipt · #43 rate · #48 journal · #49 lock(comment) · #50 gonuts
#51 replay claim · #52 init(+nsec) · #53 doctor(+nsec check) · #54 per-AP secrets
#55 operator guide · #56 delegated report · #57 base64 padding
#58 compose socket (host-networking) · **#59 split-token boundary (Access-Accept)**

### Bugs found by RUNNING, not reading
1. #59 `TokenSplitLen=200` is mid-quantum (194%4=2) -> no split token could EVER work.
   #57 fixed tail padding but claimed "the only thing wrong" — wrong, corrected on PR.
2. #58 compose published no shim port; FreeRADIUS is host-networked so service
   names cannot resolve. Three loopback-in-container bugs in this repo so far.
3. #52/#53 `init` never emitted TOLLGATE_OPERATOR_NSEC -> daemon crash loop.
4. FILED #60: FreeRADIUS image ships `radsec` site enabled but lacks
   proto_auth.so; radiusd -X refuses to start, -XC passes (never loads the site).
5. FIXED in #59 (a3d008b): mint-testnut.js split at a flat 200 too. Both sides now
   share one aligned rule. Found a third bug doing it: for a 454-byte token the
   feasible window starts at 201 (unaligned), so a downward-only search left a
   254-byte tail — 1 octet over the RFC limit. Both impls now scan the window.
6. FILED: gonuts NUT-07 gap -> OpenTollGate/tollgate-module-basic-go#1278
   (gonuts-tollgate has issues AND discussions disabled). Stated honestly: the
   callers I read fail SAFE; it is a conformance gap, not a proven fund loss.

6. FIXED #61: reply said "4 sat = 0m access" beside Session-Timeout=40, AND
   "0m remaining" on resume at 30s left. formatDuration() -> 40s / 1m / 1m30s.
   Verified live BOTH paths: "= 40s access" + Session-Timeout=40;
   "30s remaining" + Session-Timeout=30.

## Phase 3 flow question RESOLVED (no flow added)
scripts/flows/ is a curated onboarding set: only "tollgate" appears in 2 files out
of ~30 registry presets. radius-nas IS reachable via profile/builder.py:595
(cfg.use_cases iterates the registry) and is covered by
test_use_case_transport_sweep.py REQUIRED_PARAMS. Said so on #924 and offered to
add a named flow entry if one is actually wanted.

## PHASE 1 EXIT GATE: MEASURED GREEN (this turn)
  pr/fund-path-receipt   build=0 test=0 fails=0 race=0
  pr/rate-single-source  build=0 test=0 fails=0 race=0
  pr/receive-journal     build=0 test=0 fails=0 race=0
  pr/unit-allowlist      build=0 test=0 fails=0 race=0
  pr/replay-guard-claim  build=0 test=0 fails=0 (docs-only)
  baseline clean main:   build=0 test=0
  Caveat: -race ./internal/auth/ flakes in TestSessionStoreConcurrent = the
  non-atomic Sessions.Save defect itself (#42). 3/3 clean on #61's branch.

## conwrt #924 additions
- 63685489: Rust shell-safety gate at profiles.rs:1312 had NO test; golden passes
  with the guard deleted. Added rejection test, mutation-proven.
- packages_remove wpad-basic-mbedtls -> wpad-mbedtls verified present.
- Golden uses GOLDENplaceholder..., no real secret.

## Verified against the REAL cdk-cli 0.18.3 (this turn)
- Successful receive: EXIT=0 + "Received: 2"  <-- NOT exit 1. The brief's
  "exits 1 on success" is v0.16.0 only. #40's design parses the receipt and
  ignores the exit code, so it is correct for BOTH versions. Noted on #40.
- Malformed token: exit status 1 + "Encoded text cannot have a 6-bit remainder".
- Fake-cdk-cli suite covers success-exit-0, success-exit-1, silent-after-swap,
  garbage stdout. All 5 pass.

## Unit-validation ordering PROVEN (this turn)
- RedeemCalled==0 assertion is real. Mutation 1 (delete check) fails 2 tests.
  Mutation 2 (move check AFTER Redeem) fails with "Redeem was called 1 times for
  an unacceptable unit — proofs would be spent on a rejected credential".
  That is the fund-loss property, pinned.

## Full live chain proven (server side)
init -> compose up -> daemon boots -> real mint token -> shim -> Access-Accept,
replay resumes. NOT proven: a real supplicant through a real AP radio.

### Environment facts (rebuild cost, don't rediscover)
- Mint: `CDK_MINTD_WORK_DIR=... cdk-mintd config init --new-mint --file cfg.toml`,
  then `cdk-mintd --work-dir DIR`. Needs env: mnemonic + stripped postgres blocks.
- MUST listen 0.0.0.0 and live INSIDE compose net (mintc) — ufw INPUT DROP blocks
  bridge->host, and 127.0.0.1 inside a container is the container.
- Daemon needs `TOLLGATE_TEST_MINT_PATTERN` to allowlist the mint URL
  (TOLLGATE_MINT alone is NOT the allowlist).
- shim args: `<username> <mac> [password] [cleartext] [nas-id] [client-ip]`.
- eapol_test v2.10 in debian:stable-slim aborts (wpa_init_conf); use the shim.

## BLOCKED (needs Felix)
- GHCR anonymous pull 403 — no pull-only path (Phase 2.3).
- Phase 4 hardware EAP: needs a live client; test_status stays honest.
