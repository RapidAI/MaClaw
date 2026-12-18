set -u
echo "=== hub urls on the node ==="
grep -hE '^BOTNODE_HUB_URL=|^MACLAW_HUB_URL=' /etc/maclaw/botnode.env /etc/maclaw/maclawsrv.env 2>/dev/null
echo
echo "=== srv data tree (names only) ==="
find /var/lib/maclaw/srv -maxdepth 4 \( -type f -o -type d \) 2>/dev/null | head -40
echo
echo "=== instance store: bot ids / node ids ==="
for f in $(find /var/lib/maclaw/srv -maxdepth 4 -type f \( -name '*.json' -o -name '*.db' \) 2>/dev/null | head -12); do
  echo "--- $f ($(stat -c %s "$f") bytes)"
done
echo
echo "=== grep bot ids + codegen in the srv data (urls only, keys masked) ==="
grep -rl "codegen.qianxin-inc.cn" /var/lib/maclaw/srv --include=*.json 2>/dev/null | head -10
echo "--- bot id 2fab545e2bf15074 present in:"
grep -rl "2fab545e2bf15074" /var/lib/maclaw/srv 2>/dev/null | head -10
echo "--- bot id 784078aaa2b2ad28 (the one that worked on 12-10) present in:"
grep -rl "784078aaa2b2ad28" /var/lib/maclaw/srv 2>/dev/null | head -10
echo
echo "=== the 12-10 bot's instance metadata (urls and ids only) ==="
grep -rhoE '"(hub_bot_id|hub_bot|hub_user_id|hub_tenant_id|hub_llm_service_group_id|url|name)"[[:space:]]*:[[:space:]]*"[^"]{0,80}"' /var/lib/maclaw/srv 2>/dev/null | sort -u | head -40
