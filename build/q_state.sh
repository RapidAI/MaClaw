set -u
DB=/data/soft/hub/data/codeclaw-hub.db
for k in edge_nodes desktop_service bot_management; do
  sqlite3 "$DB" "select value_json from system_settings where key='$k';" > /tmp/mc_$k.json
done
python3 - <<'PY'
import json, re
SECRET = re.compile(r'(secret|token|password|api_key|api_secret|hash)', re.I)

def redact(o):
    if isinstance(o, dict):
        return {k: ("***" if SECRET.search(k) else redact(v)) for k, v in o.items()}
    if isinstance(o, list):
        return [redact(v) for v in o]
    return o

def load(k):
    raw = open('/tmp/mc_%s.json' % k, encoding='utf-8').read().strip()
    if not raw:
        return None
    obj = json.loads(raw)
    if isinstance(obj, dict) and 'value' in obj:
        v = obj['value']
        if isinstance(v, str):
            try:
                v = json.loads(v)
            except Exception:
                pass
        return v
    return obj

print("========== edge_nodes ==========")
print(json.dumps(redact(load('edge_nodes')), ensure_ascii=False, indent=1)[:4000])

print("========== desktop_service ==========")
print(json.dumps(redact(load('desktop_service')), ensure_ascii=False, indent=1)[:4000])

bm = load('bot_management') or {}
print("========== bot_management ==========")
print("owner_node:", json.dumps(bm.get('owner_node'), ensure_ascii=False))
print("node_links:", json.dumps([{k: ('***' if SECRET.search(k) else v) for k, v in (l or {}).items() if k in ('node_id','base_url','ma_claw_tenant_id','connection','principals')} for l in (bm.get('node_links') or [])], ensure_ascii=False)[:1200])
bots = bm.get('bots') or []
print("bots:")
for b in bots:
    print("  ", json.dumps({k: b.get(k) for k in ('id','name','node_id','computer_node_id','desktop_mode','instance_id','owner_user_id','created_at','srv_id','server_id') if k in b}, ensure_ascii=False))
print("principals:", json.dumps([{k: ('***' if SECRET.search(k) else v) for k, v in (p or {}).items() if k in ('hub_user_id','user_id','tenant_id')} for p in (bm.get('principals') or [])], ensure_ascii=False))
print("base_url:", bm.get('base_url'))
PY
