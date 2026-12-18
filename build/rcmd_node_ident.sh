set -u
echo "=== node identity (botnode state) ==="
for f in $(find /var/lib/maclaw/botnode -maxdepth 2 -type f -name '*.json' 2>/dev/null | head -5); do
  echo "--- $f"
  grep -oE '"(node_id|nodeId|id|name|tenant_id|has_srv|has_desktopd|direct_base)"[[:space:]]*:[[:space:]]*"[^"]*"' "$f" 2>/dev/null | head -12
done
echo
echo "=== srv side: user id <-> hub id mapping (keys masked) ==="
for c in /var/lib/maclaw/srv/tenants/*/users/*/config/app_config.json; do
  echo "--- $c"
  grep -oE '"(hub_user_id|hub_tenant_id|user_id)"[[:space:]]*:[[:space:]]*"[^"]*"' "$c" 2>/dev/null | head -5
  echo "    providers (name+url only):"
  grep -oE '"(name|url|model)"[[:space:]]*:[[:space:]]*"[^"]{0,90}"' "$c" 2>/dev/null | head -12
done
echo
echo "=== the working bot instance metadata on this srv (ids + urls) ==="
python3 - <<'PY' 2>/dev/null || strings /var/lib/maclaw/srv/state/service.db | grep -E "hub_bot_id|hub_user_id|instance" | head -20
import sqlite3
db = sqlite3.connect("file:/var/lib/maclaw/srv/state/service.db?mode=ro", uri=True)
for (name,) in db.execute("select name from sqlite_master where type='table'"):
    try:
        rows = db.execute("select * from %s limit 3" % name).fetchall()
    except Exception:
        continue
    for row in rows:
        text = " | ".join(str(c) for c in row)
        if "hub_bot_id" in text or "instance" in text.lower():
            print(name, "::", text[:400])
PY
echo
echo "=== hub-side instance names on this srv ==="
strings /var/lib/maclaw/srv/state/service.db 2>/dev/null | grep -oE '"(name|hub_bot_id|hub_user_id|hub_tenant_id|description)"[[:space:]]*:[[:space:]]*"[^"]{0,60}"' | sort -u | head -30
