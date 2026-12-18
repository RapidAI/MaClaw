
L=/var/lib/maclaw/srv/logs/maclaw_srv.log
echo "=== count bot-intake ==="
grep -c "bot-intake" $L
echo
echo "=== all bot-intake lines ==="
grep -n "bot-intake" $L | tail -40
echo
echo "=== lines mentioning 2fab545e2bf15074 ==="
grep -n "2fab545e2bf15074" $L | tail -20
echo
echo "=== lines around 15:56 (any time-like marker) ==="
grep -nE "2026-12-14 15:5[0-9]|2026/12/14 15:5[0-9]|15:5[0-9]:" $L | tail -40
echo
echo "=== tail 25 of srv log ==="
tail -25 $L
