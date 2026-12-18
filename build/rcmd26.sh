echo '=== srv 实例目录 ==='
ls -la /var/lib/maclaw/srv/tenants/*/users/*/ 2>/dev/null | head -30
echo '=== 实例里找 bot ==='
for F in /var/lib/maclaw/srv/tenants/*/users/*/instances/*.json /var/lib/maclaw/srv/tenants/*/users/*/instances/*; do
  [ -f "$F" ] || continue
  if grep -q 'bot_2fab545e2bf15074' "$F" 2>/dev/null; then
    echo "HIT $F"
    head -c 700 "$F"; echo
  fi
done
echo '=== grep 目录名 ==='
find /var/lib/maclaw/srv/tenants -maxdepth 4 -type d 2>/dev/null | head -20
