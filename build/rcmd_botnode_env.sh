#!/bin/bash
echo "=== botnode.env keys (names only, values hidden) ==="
if [ -f /etc/maclaw/botnode.env ]; then
  sed -n 's/^\([A-Z_][A-Z0-9_]*\)=.*/\1/p' /etc/maclaw/botnode.env
  echo "--- MACLAW_ADMIN_SECRET present? ---"
  grep -c '^MACLAW_ADMIN_SECRET=' /etc/maclaw/botnode.env
fi
echo "=== srv env keys (names only) ==="
sed -n 's/^\([A-Z_][A-Z0-9_]*\)=.*/\1/p' /etc/maclaw/maclawsrv.env 2>/dev/null
echo "=== botnode env file from systemd ==="
systemctl show maclaw-botnode -p EnvironmentFiles --no-pager
