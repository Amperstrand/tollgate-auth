#!/bin/sh
# tollgate-shim-tcp-wrapper.sh — invoked by FreeRADIUS cashu-exec module.
#
# FreeRADIUS's rlm_exec runs programs with a near-empty environment
# (`PWD=/` only — no PATH, no TOLLGATE_*, no inheritance from
# /etc/default/freeradius). This wrapper sets TOLLGATE_SOCKET explicitly
# so the shim dials the daemon over TCP (the only viable mode when the
# daemon runs in a container and the shim runs in the FreeRADIUS container
# — Unix-socket sharing across containers is awkward).
#
# Why a wrapper instead of just setting the env var globally?
# rlm_exec explicitly sanitizes the environment to prevent exactly that.
# The wrapper is the documented escape hatch.
#
# Why not modify the shim to read /etc/tollgate/socket.conf?
# Possible, but adds a runtime file dependency. The wrapper keeps the
# shim source clean and the configuration in one obvious place.
#
# The fallback below MUST match the FreeRADIUS image's own ENV
# (docker/freeradius/Dockerfile: ENV TOLLGATE_SOCKET=tcp://tollgate-daemon:8094).
# Because rlm_exec strips the environment, the fallback is what actually runs —
# so if the two disagree, the image is configured correctly and still dials the
# wrong address.
#
# It must NOT be a loopback address. Inside the FreeRADIUS container 127.0.0.1
# is that container, not the daemon, and not the host: using a loopback default
# here produced
#   Shim error: dial tcp 127.0.0.1:18094: connect: connection refused
#   Reply-Message = "Rejected: auth daemon unavailable"
# on every request in the compose stack, with nothing in the log explaining
# why. docker/deploy-containers.sh uses host networking and publishes the
# daemon on host port 18094, so it sets TOLLGATE_SOCKET explicitly — that path
# is unaffected by this default.
#
# Override with TOLLGATE_SOCKET when running the wrapper by hand or in a test.
set -eu

export TOLLGATE_SOCKET="${TOLLGATE_SOCKET:-tcp://tollgate-daemon:8094}"

exec /usr/local/bin/tollgate-shim "$@"
