#!/bin/sh
# tini's supervised child (step 10b AC-1): bridges the container's loopback
# HTTPS_PROXY target to the trusted model proxy's mounted Unix socket, for the
# whole life of the container, then waits so every later podman exec turn
# finds the bridge already listening.
set -eu

: "${FARO_MODEL_PROXY_SOCKET:?FARO_MODEL_PROXY_SOCKET is required}"

socat TCP-LISTEN:8080,bind=127.0.0.1,fork,reuseaddr "UNIX-CONNECT:${FARO_MODEL_PROXY_SOCKET}" &
bridge_pid=$!

term() {
  kill "$bridge_pid" 2>/dev/null || true
  wait "$bridge_pid" 2>/dev/null || true
  exit 0
}
trap term TERM INT

wait "$bridge_pid"
