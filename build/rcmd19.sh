TOK=$(grep -E '^MACLAW_ADMIN_SECRET=' /etc/maclaw/maclawsrv.env | cut -d= -f2-)
timeout 30 curl -s -m 25 -H "X-MaClaw-Admin-Secret: $TOK" "http://127.0.0.1:18080/api/v1/admin/export?tenant_id=tenant_default&user_id=u_1774953507292043644&include_secrets=true&confirm=true&include_messages=false&include_runs=false&include_audit=false" -o /tmp/exp3.json
echo "bytes=$(wc -c < /tmp/exp3.json)"
head -c 200 /tmp/exp3.json; echo
