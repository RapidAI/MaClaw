echo '=== 33-byte response ==='
cat /tmp/exp2.json; echo
echo '=== admin secret prefix ==='
grep -E '^MACLAW_ADMIN_SECRET=' /etc/maclaw/maclawsrv.env | cut -c1-40
echo '=== try plain config endpoint ==='
TOK=$(grep -E '^MACLAW_ADMIN_SECRET=' /etc/maclaw/maclawsrv.env | cut -d= -f2-)
timeout 20 curl -s -m 15 -H "Authorization: Bearer $TOK" "http://127.0.0.1:18080/api/v1/admin/tenants/tenant_default/users/u_1774953507292043644/config" -o /tmp/cfg.json
echo "bytes=$(wc -c < /tmp/cfg.json)"
head -c 300 /tmp/cfg.json; echo
