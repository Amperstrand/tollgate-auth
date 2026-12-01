#!/bin/sh
# Test: the FreeRADIUS shim must be able to reach the daemon in every shipped
# deployment. This pins the property that actually broke, not a surface detail.
#
# Background — why this is easy to get wrong:
#
# Both shipped deployments run FreeRADIUS with host networking
# (`--network host` / `network_mode: host`) for UDP 1812 performance and RadSec.
# Under host networking the container shares the host's network namespace, so:
#
#   * 127.0.0.1 inside the FreeRADIUS container IS the host
#   * compose service names DO NOT resolve — there is no compose DNS
#     (verified: `getent hosts tollgate-daemon` in a --network host container
#     returns nothing)
#
# Therefore the shim's socket MUST be a host address:port the daemon actually
# publishes, and the daemon MUST publish it.
#
# The bug this pins: compose published only 8091 (HTTP) for the daemon and no
# shim port at all, while the FreeRADIUS service ran network_mode: host. There
# was no address at which the shim could reach the daemon, so every auth request
# returned 'Rejected: auth daemon unavailable'.
set -eu

HERE=$(cd "$(dirname "$0")" && pwd)
ROOT="$HERE/.."
WRAPPER="$ROOT/scripts/tollgate-shim-tcp-wrapper.sh"
COMPOSE_DIR="$ROOT/docker/compose"
FAILED=0

fail() {
    echo "FAIL: $1" >&2
    FAILED=1
}

# Canonical host port the daemon publishes for the shim, per deploy-containers.sh
CANONICAL_PORT=18094

# --- 1. Wrapper fallback must be a host-reachable address -------------------
# A compose service name cannot work: FreeRADIUS runs under host networking.
fallback=$(sed -n 's/.*TOLLGATE_SOCKET:-\([^}]*\)}.*/\1/p' "$WRAPPER" | head -1)
[ -n "$fallback" ] || fail "could not read the wrapper's TOLLGATE_SOCKET fallback"

case "$fallback" in
    *tollgate-daemon*|*tollgate_daemon*)
        fail "wrapper falls back to '$fallback', a compose service name.
      FreeRADIUS runs with network_mode: host, where compose DNS does not exist.
      Verified: 'getent hosts tollgate-daemon' in a --network host container fails."
        ;;
esac

case "$fallback" in
    *":$CANONICAL_PORT") ;;
    *) fail "wrapper falls back to '$fallback', but the canonical published host
      port is $CANONICAL_PORT (docker/deploy-containers.sh: -p 127.0.0.1:$CANONICAL_PORT:8094)." ;;
esac

# --- 2. An explicit TOLLGATE_SOCKET must still win --------------------------
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
sed 's|exec /usr/local/bin/tollgate-shim|printf "%s\\n" "$TOLLGATE_SOCKET"|' \
    "$WRAPPER" > "$TMP/w.sh"
chmod +x "$TMP/w.sh"
got=$(TOLLGATE_SOCKET=tcp://10.1.2.3:9999 "$TMP/w.sh" 2>/dev/null || true)
case "$got" in
    tcp://10.1.2.3:9999) ;;
    *) fail "explicit TOLLGATE_SOCKET not honoured (got '$got')" ;;
esac

# --- 3. Every compose file that runs FreeRADIUS on host networking must
#        publish the daemon's shim port -------------------------------------
for f in "$COMPOSE_DIR"/*.yml; do
    [ -f "$f" ] || continue
    name=$(basename "$f")

    grep -q '^  freeradius:' "$f" || continue
    freerad=$(awk '/^  freeradius:/{p=1} p&&/^  [a-z]/&&!/^  freeradius:/{p=0} p' "$f")
    case "$freerad" in
        *"network_mode: host"*) ;;
        *) continue ;;  # bridge networking: service names DO resolve, not our problem
    esac

    if ! grep -qE "127\.0\.0\.1:$CANONICAL_PORT:8094|[^0-9]$CANONICAL_PORT:8094" "$f"; then
        fail "$name runs FreeRADIUS with network_mode: host, but never publishes
      the daemon's shim port $CANONICAL_PORT. The shim therefore has no address
      to dial and every auth request returns 'Rejected: auth daemon unavailable'."
    fi
done

if [ "$FAILED" -eq 0 ]; then
    echo "ok: shim socket is reachable under host networking in every compose file"
fi
exit "$FAILED"
