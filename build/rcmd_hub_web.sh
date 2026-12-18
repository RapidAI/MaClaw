set -u
echo "=== admin static assets on disk ==="
ls -la /data/soft/hub/web 2>/dev/null | head -20 || echo "no /data/soft/hub/web"
ls -la /data/soft/hub/web/admin 2>/dev/null | head -30 || echo "no /data/soft/hub/web/admin"
echo
echo "=== search bot-tab.js ==="
find /data/soft/hub -name 'bot-tab.js' -not -path '*/node_modules/*' 2>/dev/null | head -10
echo
echo "=== hub dir layout ==="
ls -la /data/soft/hub | head -30
echo
echo "=== start.sh ==="
cat /data/soft/hub/start.sh 2>/dev/null | head -60
