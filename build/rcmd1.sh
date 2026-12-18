L=/var/lib/maclaw/srv/logs/maclaw_srv.log
echo '=== lines ==='
wc -l "$L"
echo '=== 北京天气 hits ==='
grep -n '北京天气' "$L" | tail -20
echo '=== 开工 hits ==='
grep -n '开工' "$L" | tail -30
echo '=== tail 80 ==='
tail -80 "$L"
