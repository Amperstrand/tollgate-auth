#!/bin/sh
# Test for scripts/tollgate-shim-tcp-wrapper.sh
#
# The wrapper exists because FreeRADIUS's rlm_exec strips the environment to
# `PWD=/`, so the shim cannot inherit TOLLGATE_SOCKET. The wrapper sets it.
#
# The bug this pins: the wrapper's fallback was a hardcoded
# `tcp://127.0.0.1:18094`. That is correct for docker/deploy-containers.sh,
# which publishes the daemon on host port 18094 — but WRONG inside the compose
# stack, where the daemon is reachable as tollgate-daemon:8094 and 127.0.0.1
# inside the FreeRADIUS container is the container itself.
#
# The Dockerfile sets ENV TOLLGATE_SOCKET="tcp://tollgate-daemon:8094" for
# exactly that reason. But rlm_exec strips it, so the wrapper's fallback wins
# and every auth request dies with:
#
#   Shim error (socket=tcp://127.0.0.1:18094): dial tcp ... connection refused
#   Reply-Message = "Rejected: auth daemon unavailable"
#
# Observed against the real built image, not inferred.
set -eu

HERE=$(cd "$(dirname "$0")" && pwd)
WRAPPER="$HERE/../scripts/tollgate-shim-tcp-wrapper.sh"
FAILED=0

fail() {
    echo "FAIL: $1" >&2
    FAILED=1
}

[ -f "$WRAPPER" ] || { echo "FAIL: wrapper not found at $WRAPPER" >&2; exit 1; }

# The wrapper execs the shim; make it observable without a shim binary by
# substituting a stub on PATH is not possible (absolute path), so assert on
# the script's own text and on its behaviour via a temporary copy.
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

# --- 1. The fallback must NOT be a loopback address -------------------------
# A loopback default is the specific defect: inside a container, 127.0.0.1 is
# the container, not the daemon.
if grep -qE 'TOLLGATE_SOCKET:-tcp://(127\.0\.0\.1|localhost)' "$WRAPPER"; then
    fail "wrapper falls back to a loopback address. Inside the FreeRADIUS
      container that resolves to the container itself, not the daemon, so every
      auth request returns 'Rejected: auth daemon unavailable'."
fi

# --- 2. An explicit TOLLGATE_SOCKET must be honoured ------------------------
# rlm_exec strips the env, but the wrapper is also run by hand and by tests;
# when the variable IS present it must win over the fallback.
sed 's|exec /usr/local/bin/tollgate-shim|printf "%s\\n" "$TOLLGATE_SOCKET"|' \
    "$WRAPPER" > "$TMP/w.sh"
chmod +x "$TMP/w.sh"

got=$(TOLLGATE_SOCKET=tcp://daemon.internal:8094 "$TMP/w.sh" 2>/dev/null || true)
case "$got" in
    tcp://daemon.internal:8094) ;;
    *) fail "explicit TOLLGATE_SOCKET not honoured (got '$got')" ;;
esac

# --- 3. The fallback must match what the compose stack actually serves -----
# The compose file publishes the daemon as the service name on 8094. If the
# wrapper's fallback disagrees, a default compose deploy cannot authenticate.
COMPOSE="$HERE/../docker/compose/docker-compose.yml"
DOCKERFILE="$HERE/../docker/freeradius/Dockerfile"

if [ -f "$COMPOSE" ] && [ -f "$DOCKERFILE" ]; then
    fallback=$(sed -n 's/.*TOLLGATE_SOCKET:-\([^}]*\)}.*/\1/p' "$WRAPPER" | head -1)
    image_env=$(sed -n 's/.*ENV TOLLGATE_SOCKET="\([^"]*\)".*/\1/p' "$DOCKERFILE" | head -1)

    if [ -n "$fallback" ] && [ -n "$image_env" ] && [ "$fallback" != "$image_env" ]; then
        fail "wrapper fallback ($fallback) disagrees with the FreeRADIUS image's
      own ENV ($image_env). Because rlm_exec strips the env, the fallback is what
      actually runs — so the image is configured correctly and dials the wrong
      address anyway."
    fi
fi

if [ "$FAILED" -eq 0 ]; then
    echo "ok: shim TCP wrapper socket resolution is consistent"
fi
exit "$FAILED"
