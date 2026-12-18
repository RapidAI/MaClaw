echo '=== instances 目录 ==='
ls -la /var/lib/maclaw/srv/tenants/*/users/*/instances/ 2>/dev/null
echo
echo '=== 实例内容（前 500 字节） ==='
for F in /var/lib/maclaw/srv/tenants/*/users/*/instances/*; do
  [ -f "$F" ] || continue
  echo "--- $F"
  head -c 500 "$F"; echo
done
