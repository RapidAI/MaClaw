#!/usr/bin/env bash
# Smoke check for MRDP/2 inside a maclaw-gui:2 container.
set -euo pipefail

CONTAINER="${1:?usage: smoke_mrdp2.sh <container-name>}"
PORT="${MRDP_PORT:-6081}"

echo "[smoke-mrdp2] Checking maclaw-rdpd binary path (must not be /opt or /usr/local)"
docker exec "$CONTAINER" test -x /usr/bin/maclaw-rdpd

echo "[smoke-mrdp2] Checking Xorg dummy / XRandR availability"
docker exec "$CONTAINER" sh -lc "command -v xrandr >/dev/null && (command -v Xorg >/dev/null || command -v Xvfb >/dev/null)"

echo "[smoke-mrdp2] Checking maclaw-rdpd listener on :${PORT}"
docker exec "$CONTAINER" sh -lc "curl -sS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:${PORT}/healthz | grep -qE '^(200|401)$'"

echo "[smoke-mrdp2] PASS"
