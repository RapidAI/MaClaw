
echo "=== /etc/maclaw files ==="
ls -la /etc/maclaw/ 2>&1
echo
echo "=== botnode.json ==="
cat /etc/maclaw/botnode.json 2>/dev/null || cat /opt/maclaw-node/botnode.json 2>/dev/null || echo "(not at those paths)"
echo
echo "=== botnode journal: enroll/tenant/node ==="
journalctl -u maclaw-botnode --since "2026-12-09 00:00:00" --no-pager 2>&1 | grep -iE "enroll|tenant|node_id|attach|srv|error|code" | tail -40
echo
echo "=== desktopd journal tail ==="
journalctl -u maclaw-desktopd --since "2026-12-14 14:00:00" --no-pager 2>&1 | tail -30
echo
echo "=== srv owner config provider fields (values for name/url/model only) ==="
grep -oE '"(name|url|model|is_hub_service|inherit_hub|provider)"[[:space:]]*:[[:space:]]*("[^"]*"|[a-z]+)' /var/lib/maclaw/srv/tenants/tenant_b50e4314-2315-4c2c-82db-5b7744ea98f0/users/user_e2c35410-4b05-47ee-8229-77224042e7d1/config/app_config.json | head -60
echo
echo "=== app_config top-level llm keys ==="
grep -oE '"maclaw_[a-z_]*"[[:space:]]*:[[:space:]]*("[^"]*"|[a-z]+|null)' /var/lib/maclaw/srv/tenants/tenant_b50e4314-2315-4c2c-82db-5b7744ea98f0/users/user_e2c35410-4b05-47ee-8229-77224042e7d1/config/app_config.json | head -30
echo
echo "=== DNS from node ==="
getent hosts codegen.qianxin-inc.cn 2>&1
getent hosts hub.maclaw.top 2>&1
