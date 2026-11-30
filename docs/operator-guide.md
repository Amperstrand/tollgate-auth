# Operator Deployment Guide

## Overview

This system provides Cashu ecash tokens for WiFi, SSH, and VPN access. Users pay
with Cashu tokens from an allowlisted mint. Each AP has a unique Nostr identity
for revenue attribution. Current implementation supports bootstrap-only payments,
single token per session.

## Which install path should I use?

**Containers.** Unless you have a specific reason not to, use the container
stack. It pins every component's versions together, so the FreeRADIUS config,
the shim's socket wiring, and the daemon's binary stay in step — the three things
that most often drift apart in the manual install.

Read [docker/README.md](../docker/README.md) **before starting.** As of this
writing images are built on the host rather than pulled from a registry
(anonymous pulls from `ghcr.io/amperstrand/*` are denied), so the sequence is
`make docker-build-all` then `docker/deploy-containers.sh`. That build path has
not been verified end-to-end from a clean host in this repo's current state —
confirm `docker compose ps` shows healthy containers before pointing an AP here.

The manual VPS install is kept as
[Appendix A](#appendix-a-manual-vps-install-legacy) for debugging and for
operators who must avoid containers. It is longer and has more ways to go subtly
wrong.

## Architecture (Current State)

```
Client (phone) → WiFi AP (WPA2-Enterprise) → FreeRADIUS (UDP 1812)
    → tollgate-shim (exec) → tollgate-daemon (TCP :18094 or Unix socket)
    → auth.ProcessAuth (decode → verify → redeem → accept/reject)
    → cdk-cli (Cashu token redemption to operator wallet)

Client (laptop) → WireGuard (:51820) → daemon /v1/wg/connect
    → peer allocation + auth.ProcessAuth

Client (terminal) → SSH (:2222) → chroot jail + timer
```

**Components and ports:**

- FreeRADIUS: UDP 1812 (auth), TCP 2083 (RadSec), UDP 1813 (accounting)
- tollgate-daemon: HTTP :8091, daemon socket `tcp://127.0.0.1:18094` in container
  mode or `/run/tollgate/tollgate.sock` on a bare host
- tollgate-shim: called by FreeRADIUS exec (no listener)
- SSH: port 2222
- WireGuard: UDP 51820

> **Why two socket modes.** FreeRADIUS's `rlm_exec` runs programs with a
> near-empty environment (`PWD=/` only — no `PATH`, no `TOLLGATE_*`). On a bare
> host the shim can reach a Unix socket directly. In the container stack the
> daemon and FreeRADIUS are separate containers, so the shim must dial TCP, and
> the environment has to be set by a wrapper because `rlm_exec` strips it.
> `scripts/tollgate-shim-tcp-wrapper.sh` exists for exactly this and is what the
> `cashu-exec` module should call. Pointing the module straight at the shim in
> container mode produces `Rejected: auth daemon unavailable` with no further
> explanation.

## Install and preflight

Two commands, in this order. `init` writes the files; `doctor` tells you whether
the result can actually authenticate a guest.

```bash
tollgate-auth init -out /etc/tollgate \
  -server-host radius.example.com \
  -ap-address 203.0.113.7 \
  -mint https://mint.example.com

tollgate-auth doctor -dir /etc/tollgate
```

`init` produces `secrets.env` (mode 0600), `clients.conf` scoped to the AP, and
`ap-onboarding.txt` — the exact uci block for the AP plus a matching proof
command. Feed those values to the conwrt `radius-nas` preset, or paste them into
the AP by hand.

`doctor` exits non-zero when the install cannot serve, and names the specific
thing that is wrong. It checks:

- `secrets.env` exists and is mode 0600 (it holds the operator nsec)
- `TOLLGATE_MINT` is set — empty means every token is rejected as untrusted,
  which reads like a mint fault rather than a config fault
- `clients.conf` does not carry a published placeholder secret, and the shared
  secret is at least 16 characters
- the wallet directory is **actually writable** (it writes a probe file, because
  a mode check lies when the directory is owned by another user)
- `cdk-cli` is present and executable

Run `doctor` before pointing an AP here, and again after any upgrade. A healthy
install is silent apart from an `ok` line per check.

## Verifying authentication — read this before you trust a green tick

**Do not use `radtest` to check a Cashu token.** It cannot work, and the failure
looks like a server bug.

RFC 2865 caps `User-Name` at **253 octets**. A real Cashu token is ~378
characters. `radtest` puts the token in `User-Name`, so the value is truncated or
rejected and the server answers `Rejected: invalid Cashu token format` — which
sends you looking for a decode bug that does not exist.

Real tokens also exceed FreeRADIUS's `diameter2vp` 253-byte limit **inside**
EAP-TTLS tunnels. The supported arrangement splits the token:

- **password** — first 200 bytes (starts with `cashuB`)
- **identity** — remaining ~178 bytes

The Go side detects the split and reassembles. `scripts/mint-testnut.js
--write-eapol-config` writes a supplicant config with the split already applied.

The only end-to-end proof is `eapol_test`, which simulates a real supplicant:

```bash
node scripts/mint-testnut.js --write-eapol-config /tmp/eapol.conf
eapol_test -c /tmp/eapol.conf -a 127.0.0.1 -p 1812 -s tollgate -M aa:bb:cc:dd:ee:ff -r 1 -t 30
# Success: "MPPE keys OK: 1  mismatch: 0" and "SUCCESS"
```

`radtest` is still useful for checking the server is up and the shared secret is
right — use a short LNURLw code or a dummy username for that, never a full Cashu
token. See [radius-testing.md](radius-testing.md) and
[radius-token-size.md](radius-token-size.md).

## Which EAP method can carry a token

Not every WPA2-Enterprise configuration can work.
[radius-compatibility-matrix.md](radius-compatibility-matrix.md) is the
reference; the short version:

- **EAP-TTLS + PAP** — works. The token travels in the inner password, which has
  no 253-byte limit inside the tunnel. Requires the split described above.
- **PEAP + MSCHAPv2** — cannot carry a Cashu token at all. MSCHAPv2 hashes the
  password, so the server never sees the token. Short LNURLw codes fit the
  username field; Cashu does not.

If a client cannot connect with PEAP, that is not a misconfiguration you can fix
— use TTLS.

## AP Setup with conwrt

How to flash an AP with Nostr identity for revenue attribution, and to act as a
RADIUS NAS pointing at this server.

**1. Install conwrt:**

```bash
pip install conwrt
```

Or clone from GitHub and install manually.

**2. Generate Nostr keypair:**

```bash
python3 scripts/generate_nostr_keypair.py
```

This outputs:
- nsec1... (private key, keep secret)
- npub1... (public key, AP identity)

**3. Add to config.toml:**

```toml
[use_cases.ap-nostr-id]
npub = "npub1abc..."  # from keypair generation
nsec = "nsec1xyz..."  # from keypair generation
```

**4. Configure the AP as a RADIUS NAS** with the `radius-nas` preset. It writes
the six RADIUS uci keys plus `ieee8021x=1` and swaps `wpad-basic-mbedtls` for
`wpad-mbedtls` (the basic build cannot do 802.1X, so without the swap the SSID
silently offers no EAP). Take the values from the `ap-onboarding.txt` that
`tollgate-auth init` produced — the preset uses the same field names on purpose.

**5. Flash the AP:**

```bash
python3 scripts/conwrt.py flash --model <model> --method recovery-http
```

Replace `<model>` with your AP model (e.g., tl-wr841n-v13).

**6. Verify AP configuration — on the device, not from the preset's echo:**

```sh
uci get wireless.default_radio0.auth_server
uci get wireless.default_radio0.ieee8021x
uci get wireless.default_radio0.auth_secret
wifi status      # each radio's "interfaces" list must be NON-EMPTY
```

An empty `"interfaces"` list means the `wifi-iface` section is disabled or
detached. hostapd then has nothing to serve and no EAP is offered, whatever the
uci keys say — the keys read back correctly while nothing is broadcasting. This
is the most misleading failure in this stack.

After flashing, the AP will have:
- `/etc/tollgate/ap-nsec` containing the private key (mode 600)
- `/etc/tollgate/ap-npub` containing the public key
- All wifi-iface sections with `nas_identifier` set to the npub
- RADIUS Access-Requests including NAS-Identifier: npub1abc...

## Payment Flow (How It Works Today)

Current implementation is bootstrap-only.

**1. Acquisition:**

Client gets a Cashu token from faucet, friend, or any Cashu wallet.

**2. Connection:**

Client connects to WiFi, enters token as password (EAP-TTLS+PAP).

**3. Verification:**

Daemon decodes token (V3 JSON or V4 CBOR). Checks mint allowlist (test mints only). Verifies with mint via /v1/checkstate. Redeems via cdk-cli (NUT-03 swap). Token is spent, new tokens minted to operator wallet.

**4. Session:**

Daemon returns Access-Accept with Session-Timeout (1 sat = 60 seconds).

**5. Timeout:**

When Session-Timeout expires, AP disconnects client.

**6. Reconnection:**

Client needs a NEW token to reconnect.

**Important limitations:**

- No in-session top-up
- No recurring billing
- No bandwidth-based pricing
- Token is consumed on use (spent via NUT-03 swap)
- LNURLw codes are demo-only (grant 1 hour, Lightning payment not claimed)

## Revenue Attribution (Per-AP Identification)

Each AP has a unique Nostr npub in its hostapd nas_identifier.

**1. AP identification:**

RADIUS Access-Request includes NAS-Identifier: npub1abc...

**2. Operator resolution:**

Daemon's operator registry resolves the npub. Checks registered operators first
(config file match). Falls back to ad-hoc resolution (Source="nas-id-self") for
unknown npubs.

**3. Ledger recording:**

Ledger records nas_id (the npub) for every auth event.

**4. Settlement:**

tollgate-settle groups ledger by npub, calculates each AP's share. Settlement
sent via NIP-17 gift-wrap DM to each AP's npub.

**Revenue model:**

- All tokens redeem to the gateway operator's wallet (single cdk-cli wallet)
- Settlement is a server-side calculation. APs trust the gateway to report honestly
- Revenue split is configurable (e.g., 80% AP, 20% gateway)
- For trustless operation, each AP would need its own wallet (future work)

## Upgrade Path (Beyond Bootstrap)

When bootstrap tokens aren't enough, three options.

**Option A: Captive Portal + RADIUS CoA**

Client gets bootstrap access via Cashu token. While connected, browser hits
captive portal (OpenNDS on the AP). Portal shows remaining time, offers top-up
via Cashu or Lightning. Daemon extends session via RADIUS CoA (RFC 5176) without
disconnecting.

Requires: OpenNDS/CoovaChilli on AP, HTTP payment API on daemon, CoA support in
FreeRADIUS.

**Option B: Spilman Payment Channel**

Bootstrap token gets client online. Client opens Lightning payment channel with
gateway. Per-second micropayments stream over the channel. No Session-Timeout.
Connection lasts as long as payments flow. Payment moves from RADIUS to HTTP (no
253-byte attribute limit).

Requires: LND or CLN node, Spilman channel protocol.

**Option C: L402-over-RADIUS (Lightning Preimage)**

Phase 1: Client sends "request-invoice" as password, gets BOLT11 invoice in
Reply-Message. Phase 2: Client pays invoice, returns 64-char hex preimage as
password. Daemon verifies sha256(preimage) == payment_hash → Access-Accept. 64
hex chars fits trivially in RADIUS (vs a ~378-byte Cashu token). No external mint
calls, pure local verification.

Requires: LND or CLN node with hold invoice support.

## Limitations and Intentional Design Decisions

**Not implemented:**

- In-session top-up (requires CoA or captive portal)
- Automated settlement execution (settlement tool exists but requires manual trigger)
- Rate limiting

**Intentional design decisions:**

- No rate limiting; frictionless access, test tokens are free
- LNURLw codes grant access without claiming the Lightning payment (demo feature)
- Test mints only (real-money support requires changing the mint allowlist regex)

**Security considerations:**

- Guests on SSH get arbitrary code execution in a chroot jail
- No resource limits on guest processes
- The daemon HTTP endpoint has no authentication (bound to localhost)

> The shipped `clients.conf` uses `0.0.0.0/0` with `secret = tollgate`. That
> secret is **published in this repository** — anyone who has read it can
> authenticate as a NAS. For a single AP use the scoped stanza `tollgate-auth
> init` writes; for more than one, use `tollgate-auth-clients`, which writes one
> stanza per AP and removes the `0.0.0.0/0` catch-all.

## Operational Tasks

**Preflight / post-upgrade check:**

```bash
tollgate-auth doctor -dir /etc/tollgate
```

**Add a NAS with its own secret:**

```bash
tollgate-auth-clients -file /etc/freeradius/3.0/clients.conf -name ap2 -address 203.0.113.11
tollgate-auth-clients -check -file /etc/freeradius/3.0/clients.conf
```

**Check daemon health:**

```bash
curl http://localhost:8091/healthz
curl http://localhost:8091/readyz
```

**Check wallet balance:**

```bash
sudo -u cashu-wallet cdk-cli --work-dir /var/lib/cashu-wallet balance
```

**View recent auth events from ledger:**

```bash
tail -100 /opt/cashu-tollgate/ledger.jsonl | jq 'select(.event_type=="auth_accept")'
```

**Count revenue per AP (by npub):**

```bash
cat /opt/cashu-tollgate/ledger.jsonl | jq -r 'select(.nas_id) | .nas_id' | sort | uniq -c | sort -rn
```

**Run settlement (dry run first):**

```bash
tollgate-settle --dry-run
tollgate-settle
```

**Add a new AP to the operator registry:**

Edit `/etc/tollgate/operators.json`:

```json
{"operators":[{"id":"ap-lobby","payout_npub":"npub1abc...","match":{"nas_id":"npub1abc..."}}]}
```

## Ledger and Revenue Tracking

The daemon records every authentication event to an append-only ledger for revenue attribution and wallet reconciliation.

**Ledger file location:** `/opt/cashu-tollgate/ledger.jsonl`

**Entry format (JSONL, one JSON object per line):**

- timestamp (RFC3339 UTC)
- event_type (auth_accept or auth_reject)
- nas_id (AP's Nostr npub — identifies which AP earned the revenue)
- nas_ip (AP's IP address)
- mac (client device MAC)
- payment_type (cashu or lnurlw)
- amount_sat (how much was paid — 0 for LNURLw demo)
- duration_sec (what was sold — seconds of access)
- mint_url (which Cashu mint)
- token_hash (unique token identifier — one per session)
- session_class (HMAC-signed session reference for RADIUS accounting)
- operator_id (gateway operator identifier)

**Querying the ledger:**

```bash
# Count entries per AP (by npub)
sudo cat /opt/cashu-tollgate/ledger.jsonl | jq -r 'select(.nas_id) | .nas_id' | sort | uniq -c | sort -rn

# Revenue per AP
sudo cat /opt/cashu-tollgate/ledger.jsonl | jq -r 'select(.event_type=="auth_accept" and .nas_id) | "\(.nas_id) \(.amount_sat)"' | awk '{s[$1]+=$2; c[$1]++} END {for(k in s) print s[k], c[k], k}' | sort -rn

# All sessions for a specific AP
sudo cat /opt/cashu-tollgate/ledger.jsonl | jq 'select(.nas_id=="npub1abc...")'

# Wallet reconciliation
sudo cat /opt/cashu-tollgate/ledger.jsonl | jq '[select(.event_type=="auth_accept") | .amount_sat] | add'
# Compare with:
sudo -u cashu-wallet cdk-cli --work-dir /var/lib/cashu-wallet balance
```

The ledger is append-only JSONL. For high-volume deployments (1000+ auths/day),
consider migrating to SQLite via the existing `internal/ledger/` package
interfaces.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| `Rejected: auth daemon unavailable` | Shim cannot reach the daemon. Container mode needs `scripts/tollgate-shim-tcp-wrapper.sh` and the daemon on `:18094`; bare host needs the Unix socket path. Check `systemctl status tollgate-daemon` / `docker compose ps`. |
| `Rejected: invalid Cashu token format` | Often **not** a decode bug — a truncated token. `radtest` cannot carry a 378-char token. See [Verifying authentication](#verifying-authentication--read-this-before-you-trust-a-green-tick). |
| `Rejected: mint '...' is not allowed` | `TOLLGATE_TEST_MINT_PATTERN` does not match. |
| `Rejected: token already spent` | Correct behaviour; a token is single-use. |
| `payment processing failed` | `cdk-cli` missing, not executable, or the wrong binary. Check `cdk-cli --version`; see the download warning in Appendix A step 3. |
| Client cannot join at all | `wifi status` `"interfaces"` is empty, or `wpad-basic-mbedtls` is still installed instead of `wpad-mbedtls`. |
| AP not sending npub | Check hostapd has `nas_identifier` set; verify conwrt flashed successfully. |

## Appendix A: Manual VPS install (legacy)

Prefer the container path. This is kept for debugging and for hosts that cannot
run containers. It is **not** verified end-to-end on a clean host in this repo's
current state.

Fresh Debian 12 VPS installation.

**1. Prerequisites:**

Go 1.25+, cdk-cli, FreeRADIUS 3.x, wireguard-tools

```bash
apt-get update
apt-get install -y golang freeradius wireguard-tools
```

**2. Clone and build all binaries:**

```bash
git clone https://github.com/Amperstrand/tollgate-auth.git
cd tollgate-auth

make build-linux
make build-radius
make build-daemon
make build-shim
```

**3. Create cashu-wallet user and set up cdk-cli:**

> The download URL **must include the version**. `cdk-cli-$(uname -m)` is not an
> asset name: it returns a tiny error page, `curl -sL` writes it happily,
> `chmod +x` succeeds, and the breakage only surfaces later as
> `payment processing failed`. Take the current asset name from
> <https://github.com/cashubtc/cdk/releases> (`cdk-cli-<version>-x86_64`) and
> check the size is a real binary (~20 MB), not a few bytes.

```bash
CDK_VER=0.18.3
curl -fsSL -o /usr/local/bin/cdk-cli \
  "https://github.com/cashubtc/cdk/releases/download/v${CDK_VER}/cdk-cli-${CDK_VER}-x86_64"
chmod +x /usr/local/bin/cdk-cli
/usr/local/bin/cdk-cli --version      # must print a version

useradd -r -m -d /var/lib/cashu-wallet -s /usr/sbin/nologin cashu-wallet
chmod 700 /var/lib/cashu-wallet
sudo -u cashu-wallet cdk-cli --work-dir /var/lib/cashu-wallet balance
```

**4. Create /etc/tollgate/secrets.env with operator identity:**

Prefer `tollgate-auth init`, which generates the shared secret and sets the mode.
By hand:

```bash
mkdir -p /etc/tollgate
cat > /etc/tollgate/secrets.env << 'EOF'
TOLLGATE_OPERATOR_NPUB=npub1yourpublickeyhere
TOLLGATE_MINT=https://testnut.cashu.space
EOF
chmod 600 /etc/tollgate/secrets.env
```

**5. Deploy daemon:**

```bash
mkdir -p /opt/cashu-tollgate
cp bin/tollgate-daemon /usr/local/bin/
cp config/systemd/tollgate-daemon.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now tollgate-daemon.service
```

**6. Deploy shim:**

```bash
cp bin/tollgate-shim /usr/local/bin/
chmod +x /usr/local/bin/tollgate-shim
```

**7. Configure FreeRADIUS exec module:**

```bash
cp config/freeradius/mods-available/cashu-exec /etc/freeradius/3.0/mods-available/
ln -s /etc/freeradius/3.0/mods-available/cashu-exec /etc/freeradius/3.0/mods-enabled/
```

**8. Configure inner tunnel for EAP-TTLS+PAP:**

```bash
cp config/freeradius/sites-available/inner-tunnel /etc/freeradius/3.0/sites-available/
ln -s /etc/freeradius/3.0/sites-available/inner-tunnel /etc/freeradius/3.0/sites-enabled/
```

**9. Set up EAP-TTLS authentication:**

The repo's `eap` module sets `default_eap_type = pap`,
`copy_request_to_tunnel = yes`, `use_tunneled_reply = yes`, and
`virtual_server = "inner-tunnel"`. Without those the inner tunnel receives
`User-Name` but **no credential**, and every attempt fails with an unexplained
EAP-Failure. Copy the repo's file rather than editing a distro default.

```bash
cp config/freeradius/mods-available/eap /etc/freeradius/3.0/mods-available/
ln -s /etc/freeradius/3.0/mods-available/eap /etc/freeradius/3.0/mods-enabled/
```

**10. Configure FreeRADIUS clients:**

```bash
tollgate-auth-clients -file /etc/freeradius/3.0/clients.conf -name ap1 -address 203.0.113.7
```

**11. Start FreeRADIUS and verify:**

```bash
systemctl enable --now freeradius.service

# Is the server up and the secret right? Use a short code, NOT a token.
radtest "lnurlw1testonly" "anything" 127.0.0.1 0 <your-shared-secret>
```

For a real token use `eapol_test` — see
[Verifying authentication](#verifying-authentication--read-this-before-you-trust-a-green-tick).

**12. Set up RadSec (TCP 2083) with Let's Encrypt cert:**

```bash
apt-get install -y certbot
certbot certonly --standalone -d your-gateway-domain.com
cp /etc/letsencrypt/live/your-gateway-domain.com/fullchain.pem /etc/freeradius/3.0/certs/server.crt
cp /etc/letsencrypt/live/your-gateway-domain.com/privkey.pem /etc/freeradius/3.0/certs/server.key
chown freerad:freerad /etc/freeradius/3.0/certs/*.pem
chmod 640 /etc/freeradius/3.0/certs/*.pem
```

Update `/etc/freeradius/3.0/radsec.conf` with your domain paths.
