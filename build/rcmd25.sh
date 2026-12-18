echo '=== 找 bot 实例 ==='
grep -rl 'bot_2fab545e2bf15074' /var/lib/maclaw/srv 2>/dev/null | head -5
echo '--- 附近的 instance id ---'
strings /var/lib/maclaw/srv/state/service.db 2>/dev/null | grep -n 'bot_2fab545e2bf15074' | head -5
strings /var/lib/maclaw/srv/state/service.db 2>/dev/null | grep -oE 'inst_[0-9a-f]{6,}' | sort -u | head -10
echo '=== srv 接受的身份 ==='
grep -E 'TOKEN_SECRET|ADMIN_SECRET' /etc/maclaw/maclawsrv.env | cut -c1-30
