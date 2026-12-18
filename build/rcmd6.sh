echo '=== work container ps ==='
timeout 20 docker exec maclaw-work-8dd765c4707f484e bash -lc 'ps aux | head -25' 2>&1 | head -28
echo '=== grep id in srv log ==='
grep -c 'mxmzbeg2' /var/lib/maclaw/srv/logs/maclaw_srv.log 2>/dev/null
echo '=== botnode journal since 15:45 ==='
timeout 30 journalctl -u maclaw-botnode --since "2026-12-14 15:45:00" --no-pager 2>&1 | tail -30
echo '=== desktopd journal since 15:45 ==='
timeout 20 journalctl -u maclaw-desktopd --since "2026-12-14 15:45:00" --no-pager 2>&1 | tail -15
