set -u
LOG=/data/soft/hub/data/logs/maclaw-hub.out.log
echo "== log mtime =="; ls -l "$LOG"
echo "== bot lifecycle lines =="
grep -a -n -E "bot_12dfe48f35a9ef46|bot_ccd4f1f566c6c315|inst_8f61bfc0|inst_83340905|inst_b3d1b6cc|inst_e3ca33b6" "$LOG" 2>/dev/null | tail -40
echo "== admin_audit_logs schema =="
sqlite3 /data/soft/hub/data/codeclaw-hub.db ".schema admin_audit_logs"
echo "== recent audit rows =="
sqlite3 -line /data/soft/hub/data/codeclaw-hub.db "select * from admin_audit_logs order by rowid desc limit 12;" 2>&1 | cut -c1-400
