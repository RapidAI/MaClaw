#!/usr/bin/env bash
# Additive migration script for legacy desktopd /usr and /etc package volumes.
# Copies MRDP/2 runtime assets from maclaw-gui:2 into existing user volumes
# without overwriting user-installed apt packages.
#
# Usage:
#   migrate_mrdp_volumes.sh [IMAGE] [USR_VOLUME] [ETC_VOLUME]
# Examples:
#   migrate_mrdp_volumes.sh maclaw-gui:2
#   migrate_mrdp_volumes.sh ghcr.io/rapidai/maclaw-gui:2 maclaw-pkg-usr-abc maclaw-pkg-etc-abc
set -euo pipefail

IMAGE="${1:-maclaw-gui:2}"
USR_VOL="${2:-}"
ETC_VOL="${3:-}"

sync_usr() {
  local vol="$1"
  echo "[migrate-mrdp] Syncing MRDP/2 assets into /usr volume: ${vol}"
  docker run --rm --entrypoint sh \
    --volume "${vol}:/seed" \
    "$IMAGE" -c '
      set -e
      for rel in lib/x86_64-linux-gnu/fcitx5/libmaclaw_ime.so share/fcitx5/addon/maclaw-ime.conf; do
        if [ -f "/usr/$rel" ]; then
          mkdir -p "/seed/$(dirname "$rel")"
          cp -pf "/usr/$rel" "/seed/$rel.tmp" && mv -f "/seed/$rel.tmp" "/seed/$rel"
          echo "  synced /usr/$rel"
        fi
      done
      if [ -f /usr/bin/Xorg ] && [ ! -e /seed/bin/Xorg ]; then
        mkdir -p /seed/bin
        cp -pf /usr/bin/Xorg /seed/bin/Xorg.tmp && mv -f /seed/bin/Xorg.tmp /seed/bin/Xorg
        echo "  synced /usr/bin/Xorg"
      fi
    '
}

sync_etc() {
  local vol="$1"
  echo "[migrate-mrdp] Syncing MRDP/2 assets into /etc volume: ${vol}"
  docker run --rm --entrypoint sh \
    --volume "${vol}:/seed" \
    "$IMAGE" -c '
      set -e
      if [ -f /etc/maclaw/xorg-dummy.conf ]; then
        mkdir -p /seed/maclaw
        cp -pf /etc/maclaw/xorg-dummy.conf /seed/maclaw/xorg-dummy.conf.tmp && mv -f /seed/maclaw/xorg-dummy.conf.tmp /seed/maclaw/xorg-dummy.conf
        echo "  synced /etc/maclaw/xorg-dummy.conf"
      fi
    '
}

if [ -n "$USR_VOL" ]; then
  sync_usr "$USR_VOL"
fi
if [ -n "$ETC_VOL" ]; then
  sync_etc "$ETC_VOL"
fi
if [ -z "$USR_VOL" ] && [ -z "$ETC_VOL" ]; then
  found=0
  for vol in $(docker volume ls --format '{{.Name}}' | grep -E 'maclaw.*(usr|etc)' || true); do
    case "$vol" in
      *usr*) sync_usr "$vol"; found=1 ;;
      *etc*) sync_etc "$vol"; found=1 ;;
    esac
  done
  if [ "$found" = 0 ]; then
    echo "[migrate-mrdp] No matching legacy /usr or /etc volumes found."
  fi
fi

echo "[migrate-mrdp] Done."
