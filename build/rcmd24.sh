L=/var/lib/maclaw/srv/logs/maclaw_srv.log
echo '=== 15:5x-16:0x 非 mem-stats 行 ==='
grep -E '^time=2026-12-14T1[56]:' "$L" | grep -v '\[mem\] stats' | tail -40
echo
echo '=== decision/intake/provider/dns 关键字 ==='
grep -inE 'decision|intake|provider|no such host|dns|hub_bot|owner-llm|classif' "$L" | tail -25
echo
echo '=== 12-14 全天非 mem 行 ==='
grep -E '^time=2026-12-14' "$L" | grep -v '\[mem\] stats' | wc -l
grep -E '^time=2026-12-14' "$L" | grep -v '\[mem\] stats' | tail -15
