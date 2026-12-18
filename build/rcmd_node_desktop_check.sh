#!/bin/bash
echo "=== botnode.env (safe keys only) ==="
if [ -f /etc/maclaw/botnode.env ]; then
  grep -E '^(WITH_SRV|BOTNODE_SRV_ADDR|DESKTOPD_HUB_LINK|HUB_URL|BOTNODE_STATE)=' /etc/maclaw/botnode.env
  echo "--- has ENROLL_CODE line? ---"
  grep -c '^BOTNODE_ENROLL_CODE=' /etc/maclaw/botnode.env
else
  echo "no /etc/maclaw/botnode.env"
fi

echo "=== botnode.json keys ==="
if [ -f /var/lib/maclaw/botnode.json ]; then
  tr ',' '\n' < /var/lib/maclaw/botnode.json | sed -E 's/":.*/": <hidden>/' | sed -E 's/"[0-9a-f]{32}"/"<hidden>"/g' | head -30
else
  echo "no botnode.json"
fi

echo "=== desktopd env: token presence ==="
for f in /etc/maclaw/desktopd.env /etc/maclaw/desktopd/config.json /opt/maclaw-node/desktopd.env; do
  if [ -f "$f" ]; then
    echo "file: $f"
    grep -c '^DESKTOPD_TOKEN=' "$f" 2>/dev/null | sed 's/^/DESKTOPD_TOKEN lines: /'
    grep -E '^(DESKTOPD_HUB_LINK|DESKTOPD_HUB_URL)=' "$f" 2>/dev/null
  fi
done

echo "=== services ==="
systemctl is-active maclaw-botnode maclaw-srv maclaw-desktopd 2>/dev/null

echo "=== desktopd recent log ==="
journalctl -u maclaw-desktopd --since "2026-12-14 15:30:00" --no-pager 2>/dev/null | tail -20
