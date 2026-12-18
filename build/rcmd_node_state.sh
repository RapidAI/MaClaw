
echo "=== find botnode json ==="
find /var/lib/maclaw /opt/maclaw-node -maxdepth 3 -name '*.json' 2>/dev/null | head -20
echo
for f in $(find /var/lib/maclaw -maxdepth 3 -name 'botnode*.json' 2>/dev/null | head -3); do echo "--- $f"; cat "$f"; echo; done
echo
echo "=== botnode.env (keys only, values masked) ==="
sed -E 's/=.*/=<masked>/' /etc/maclaw/botnode.env
echo
echo "=== desktopd.env (keys only) ==="
sed -E 's/=.*/=<masked>/' /etc/maclaw/desktopd.env
echo
echo "=== botnode state dir ==="
ls -la /var/lib/maclaw/botnode 2>&1 | head -20
echo
echo "=== node srv: users + instances ==="
find /var/lib/maclaw/srv/tenants -maxdepth 4 -type d | head -30
echo
echo "=== desktopd log grep enroll/node/srv ==="
grep -inE "enroll|edge|node_id|hub|owner" /var/lib/maclaw/desktopd/logs/desktopd.log 2>/dev/null | tail -25
