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
# The fallback is the canonical published host port, because both shipped
# deployments run FreeRADIUS with `--network host` / `network_mode: host`:
#
#   docker/deploy-containers.sh : daemon publishes -p 127.0.0.1:18094:8094
#   docker/compose/*.yml        : daemon publishes -p 127.0.0.1:18094:8094
#
# Under host networking the container shares the host's network namespace, so
# 127.0.0.1 IS the host and 18094 reaches the daemon. A container-name address
# such as `tollgate-daemon:8094` would NOT work there — host-network containers
# get no compose DNS (verified: `getent hosts tollgate-daemon` inside a
# --network host container returns nothing).
#
# This is why the fallback is loopback and not a service name. If you switch
# FreeRADIUS to bridge networking, you MUST also set TOLLGATE_SOCKET explicitly
# to the service address, because then the daemon is no longer on localhost.
set -eu

export TOLLGATE_SOCKET="${TOLLGATE_SOCKET:-tcp://127.0.0.1:18094}"

exec /usr/local/bin/tollgate-shim "$@"
