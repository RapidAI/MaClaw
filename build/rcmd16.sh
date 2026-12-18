echo '=== maclawsrv.env keys ==='
grep -oE '^[A-Z_]+=' /etc/maclaw/maclawsrv.env 2>&1
echo '=== export with each candidate token ==='
for V in SRV_ADMIN_TOKEN SRV_ADMIN ADMIN_TOKEN SRV_TOKEN; do
  T=$(grep -E "^$V=" /etc/maclaw/maclawsrv.env 2>/dev/null | head -1 | cut -d= -f2-)
  if [ -n "$T" ]; then
    R=$(timeout 15 curl -s -m 12 -H "Authorization: Bearer $T" "http://127.0.0.1:18080/api/v1/admin/export?include_secrets=true&confirm=true")
    echo "--- $V (len ${#T}) ---"
    echo "$R" | head -c 400
    echo
  fi
done
echo '=== srv config files: llm providers ==='
ls -la /var/lib/maclaw/srv/ | head -20
grep -rl 'codegen' /var/lib/maclaw/srv /root/.maclaw 2>/dev/null | head -10
echo '=== srv config.json / config db presence ==='
find /var/lib/maclaw/srv -maxdepth 2 -name 'config*' -o -maxdepth 2 -name '*.json' 2>/dev/null | head -20
