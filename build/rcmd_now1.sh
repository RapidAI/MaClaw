set -u
echo "=== now ==="
date -u '+%F %T UTC'
echo
echo "=== hub version ==="
curl -fsS --max-time 5 http://127.0.0.1:9399/version
echo
echo "=== roster ==="
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
for k,l,u in cur.execute("SELECT key, length(value_json), updated_at FROM system_settings WHERE key LIKE 'bot_management%' ORDER BY key"):
    print("  key=%s len=%s updated=%s" % (k,l,u))
raw=cur.execute("SELECT value_json FROM system_settings WHERE key='bot_management'").fetchone()[0]
rec=json.loads(raw)
bots=rec.get("bots") or []
print("  bots:", len(bots))
for b in bots:
    print("   - id=%s name=%r node_id=%r inst=%r owner=%r created=%s mode=%r" % (
        b.get("id"), b.get("name"), b.get("node_id"), b.get("instance_id"), b.get("owner_user_id"), b.get("created_at"), b.get("desktop_mode")))
print("  owner_node:", json.dumps(rec.get("owner_node"), ensure_ascii=False))
print("  node_links:", [(l.get("node_id"), bool(l.get("base_url")), bool(l.get("admin_secret"))) for l in (rec.get("node_links") or [])])
PY
echo
echo "=== last 40 bot-pipeline lines ==="
grep -a "bot-pipeline" /data/soft/hub/data/logs/hub.log 2>/dev/null | tail -40 | cut -c1-250
