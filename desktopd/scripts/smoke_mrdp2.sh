#!/usr/bin/env bash
# Smoke check for MRDP/2 inside a maclaw-gui:2 container.
set -euo pipefail

CONTAINER="${1:?usage: smoke_mrdp2.sh <container-name>}"
PORT="${MRDP_PORT:-19100}"

echo "[smoke-mrdp2] Checking maclaw-rdpd binary path (must not be /opt or /usr/local)"
docker exec "$CONTAINER" sh -lc "test -x /maclaw-rdpd || test -x /usr/bin/maclaw-rdpd"

echo "[smoke-mrdp2] Checking Xorg dummy / XRandR availability"
docker exec "$CONTAINER" sh -lc "command -v xrandr >/dev/null && (command -v Xorg >/dev/null || command -v Xvfb >/dev/null)"

echo "[smoke-mrdp2] Checking maclaw-rdpd listener identity on :${PORT}"
docker exec "$CONTAINER" sh -lc '
  resp="$(curl -sS -w "\n%{http_code}" "http://127.0.0.1:'"${PORT}"'/healthz")"
  code="$(printf "%s" "$resp" | tail -n 1)"
  body="$(printf "%s" "$resp" | sed "\$d")"
  if [ "$code" = "200" ]; then
    printf "%s" "$body" | grep -q "\"mrdp_version\":2"
  elif [ "$code" = "401" ]; then
    printf "%s" "$body" | grep -q "ERR_UNAUTHORIZED"
  else
    echo "unexpected status=$code body=$body" >&2
    exit 1
  fi
'

echo "[smoke-mrdp2] PASS"
