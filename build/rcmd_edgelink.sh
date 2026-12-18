
NODE=$(grep -o '"node_id": *"[^"]*"' /var/lib/maclaw/botnode.json | head -1 | cut -d'"' -f4)
SEC=$(grep -o '"node_secret": *"[^"]*"' /var/lib/maclaw/botnode.json | head -1 | cut -d'"' -f4)
echo "node_id=$NODE"
echo "=== GET /api/v1/edge/link as the node ==="
curl -s -m 25 -H "X-Node-Id: $NODE" -H "Authorization: Bearer $SEC" \
  "https://hub.maclaw.top/api/v1/edge/link" -w "\nhttp=%{http_code}\n" | head -c 1500
echo
echo "=== srv admin secret present? ==="
grep -c '^MACLAW_ADMIN_SECRET=' /etc/maclaw/maclawsrv.env
