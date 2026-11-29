#!/bin/sh
# The server refuses to listen on anything but a loopback address, and the
# function platform only reaches a port bound to the instance. A small forwarder
# keeps the server on loopback and exposes it on the platform port.
set -eu

listen="0.0.0.0:${SHINONA_PORT}"
target="${SHINONA_ADDR}"

socat "TCP-LISTEN:${SHINONA_PORT},fork,reuseaddr" "TCP:${target}" &
forwarder=$!

stop() {
	kill "$forwarder" 2>/dev/null || true
}
trap stop EXIT INT TERM

exec /usr/local/bin/shinona