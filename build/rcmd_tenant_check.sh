
echo "=== node srv admin: users/instances listing ==="
TOK=$(grep -E '^MACLAW_ADMIN_SECRET=' /etc/maclaw/maclawsrv.env | cut -d= -f2-)
curl -s -m 20 -H "X-MaClaw-Admin-Secret: $TOK" "http://127.0.0.1:18080/api/v1/admin/export?include_secrets=false&confirm=true" -o /tmp/exp.json -w "http=%{http_code} bytes=%{size_download}\n"
echo
echo "=== node srv: instance dirs (deep) ==="
find /var/lib/maclaw/srv/tenants -type d -name 'inst*' 2>/dev/null | head -20
echo
echo "=== node srv: users list ==="
curl -s -m 20 -H "X-MaClaw-Admin-Secret: $TOK" "http://127.0.0.1:18080/api/v1/admin/users" 2>&1 | head -c 600
echo
echo
echo "=== node: does its srv know hub tenant mapping? ==="
grep -rl "tenant_default" /var/lib/maclaw/srv/tenants 2>/dev/null | head -5
echo
echo "=== node: botnode enroll tenant vs srv tenant ==="
grep -o '"tenant_id":[^,]*' /var/lib/maclaw/botnode.json
ls /var/lib/maclaw/srv/tenants/
