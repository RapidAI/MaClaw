set -u
echo "=== nginx site config for hub.maclaw.top ==="
grep -rl "hub.maclaw.top" /etc/nginx/sites-enabled /etc/nginx/conf.d 2>/dev/null | head -5
for f in $(grep -rl "hub.maclaw.top" /etc/nginx/sites-enabled /etc/nginx/conf.d 2>/dev/null | head -3); do
  echo "--- $f"
  sed -n '1,120p' $f
done
echo
echo "=== listening ports ==="
ss -lntp 2>/dev/null | head -25
echo
echo "=== hubcenter ==="
ls -la /data/soft/hubcenter 2>/dev/null | head -20
