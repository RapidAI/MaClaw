set -u
echo "== hub log files =="
ls -lt /data/soft/hub/logs/ 2>/dev/null | head -10
ls -lt /data/soft/hub/*.log 2>/dev/null | head -5
LOG=$(ls -t /data/soft/hub/logs/*.log 2>/dev/null | head -1)
echo "LOG=$LOG"
echo "== bot / move / srv events in $LOG =="
grep -a -n -E "bot_12dfe48f35a9ef46|bot_ccd4f1f566c6c315|inst_8f61bfc0|inst_83340905|inst_b3d1b6cc|inst_e3ca33b6|bot_move|BOT_MOVE|post_begin|intake_decided" "$LOG" 2>/dev/null | tail -60
