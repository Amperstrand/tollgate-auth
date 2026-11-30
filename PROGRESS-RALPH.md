# Ralph loop: RADIUS accessibility + conwrt NAS preset

## Phase 0 — baseline (DONE)

Repos cloned to `~/worktrees/ralph-radius/`:
- tollgate-auth `1b411d04d0def8fdb4c94c2025e9decc4ac4c2e2` (branch main, 0 ahead of origin/main)
- conwrt `60df5298a360abd115f57152cd5eb20011c4e7a2` (branch master, 0 ahead of origin/master)

Baselines:
- `tollgate-auth`: `make build` rc 0; `go test ./...` rc 0 (12 packages). Green before edits.
- `conwrt`: pytest + cargo baseline in progress (logs /tmp/base-pytest.log, /tmp/base-cargo.log).

Push access: no push to Amperstrand org. Forks:
- `felixfelix-bot/tollgate-auth` (created this session) — remote `fork` in the auth worktree.
- `felixfelix-bot/conwrt` (pre-existing).

## Phase 1

### 1.1 cdk-cli receipt (SUPERSEDED IN PART)
- PR: https://github.com/Amperstrand/tollgate-auth/pull/40 — **draft**, do not merge as-is.
- **Another context window opened #41 against the same function and found a bug I missed**: the `compensated` branch was unreachable dead code (lines starting "Recovered" were skipped by an earlier `continue`). I verified this independently — it is real.
- Posted review on #41: https://github.com/Amperstrand/tollgate-auth/pull/41#issuecomment-7265405916
- Posted supersede note on #40: https://github.com/Amperstrand/tollgate-auth/pull/40#issuecomment-7265408049
- What is UNIQUELY #40: the RefusibleError distinction (silent-after-swap vs clean refusal) + amount agreement. #41 collapses both into one plain error.
- Plan: if #41 merges, re-cut #40 as a small follow-up on top of it.

### 1.5 rate single-source (DONE)
- PR: https://github.com/Amperstrand/tollgate-auth/pull/43 — **draft**
- Branch: `pr/rate-single-source` @ `968a2b1`.
- 4 declarations collapsed to 1 (auth/radius/ssh said 10, fcd said 60, README said 60).
- go test = 0, -race = 0, vet clean, gofmt clean.
- Mutation: re-adding `RateSecPerSat = 10` to ssh main → TestNoLocalRateRedeclaration FAIL naming file:line.
- The grep guard found 2 more copies I had missed (fcd, fakeverity fixture).
- BEHAVIOUR CHANGE: sessions now 6x longer for the same payment. Needs a release note.

### 1.3 atomic session save (SUPERSEDED IN PART)
- #42 (other context window) already does tmp+rename for this. Do not compete.
- My delta (fsync-before-rename + MkdirAll) is committed as `78fde8f` on branch
  `pr/atomic-save-fsync-onto-42` (based on #42's `174abd5`), pushed to fork.
- Posted as a comment on #42 (GitHub refused a cross-fork stacked PR):
  https://github.com/Amperstrand/tollgate-auth/pull/42#issuecomment-7265428086
- Both mutations verified: removing fsync reddens TestSave_FsyncsBeforeRename;
  removing MkdirAll reddens TestSave_CreatesMissingDir.

### 1.4 unit validation (ALREADY COVERED)
- #44 `pr/unit-allowlist` does this, including an ordering insight I missed:
  the unit check must run BEFORE CheckState/Redeem, else a token we always
  intended to reject still burns the customer's proofs.
- Nothing for me to add. Do not duplicate.

## OPEN PRs FROM OTHER CONTEXT WINDOWS (do not duplicate)
#41 fund-path-safety (dead-branch fix) · #42 atomic-session-save · #44 unit-allowlist
My drafts: #40 (superseded in part) · #43 (rate, unique) · #38 token-transport-cap (not mine)

### Remaining
1.2 receive_intent journal · 1.3 atomic Sessions.Save · 1.4 unit validation
1.5 rate drift · 1.6 replay-guard claim · 1.7 single-writer wallet
Phase 2: init / doctor / images / operator guide / per-AP secrets + radtest gate
Phase 3: conwrt radius-nas (Python + Rust planner + golden + flow)
Phase 4: hardware under labgrid (af92 FORBIDDEN)
Phase 5: gonuts NUT-07 issue (issue only)
Phase 6: delegated-mode fate report

### 1.2 receive-intent journal (DONE)
- PR: https://github.com/Amperstrand/tollgate-auth/pull/48 — **draft**, CI gate 6/6 green
  (stamp: #issuecomment-7265592593)
- Branch `pr/receive-journal` @ `05b7d24`.
- Journal lifecycle: pending/granted/owed/abandoned. Begin BEFORE Redeem.
- Mutations: path-traversal guard removed → FAIL; not persisting → FAIL x3;
  overwrite allowed → FAIL; Begin moved AFTER Redeem → FAIL (ordering).
- Fixed a latent bug found on the way: Sessions.Save discarded its error, so a
  guest whose session failed to persist was told they were accepted. Now OWED.

### 1.5 rate single-source (CI gate green)
- Stamp: https://github.com/Amperstrand/tollgate-auth/pull/43#issuecomment-7265599334

### Phase 5 gonuts NUT-07 gap (DONE, delivered differently)
- Upstream issue NOT possible: OpenTollGate/gonuts-tollgate has issues DISABLED.
- Recorded instead as PR https://github.com/Amperstrand/tollgate-auth/pull/50 (draft),
  docs/nut07-upstream-gap.md, with verified reproducer.
- Verified: short states array accepted with err==nil (2 Ys → 1 state).
- Verified NOT a gap: 5xx → ServerError, handled correctly.

### Phase 0 owed action (DONE)
- conwrt baseline failure filed: https://github.com/Amperstrand/conwrt/issues/922
  Root cause: test stubs expanduser but load_config reads CONWRT_CONFIG/_CONFIG_PATH,
  so a gitignored config.toml at project root leaks in. 41 other errors are QEMU fixtures.

### STILL OUTSTANDING
Phase 1.6 (replay-guard claim), 1.7 (single-writer wallet), Phase 2 (all),
Phase 3 (conwrt radius_nas), Phase 4 (hardware), Phase 6 (delegated-mode report).
