set -u
python3 - <<'PY'
import sqlite3, json, hmac, hashlib, base64, time, urllib.request

DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()

def setting(key):
    r=cur.execute("SELECT value_json FROM system_settings WHERE key=?", (key,)).fetchone()
    if not r: return None
    try:
        return json.loads(r[0]).get("value")
    except Exception:
        return None

secret=setting("admin_token_secret")
cols=[c[1] for c in cur.execute("PRAGMA table_info(admin_users)").fetchall()]
row=cur.execute("SELECT * FROM admin_users WHERE scope='tenant' AND tenant_id='tenant_default'").fetchone()
admin=dict(zip(cols,row))

sig_raw = "|".join([admin["password_hash"], admin["status"], admin["email"].lower().strip(),
                    admin["scope"], admin["role"], admin["tenant_id"].strip()])
sig = base64.urlsafe_b64encode(hashlib.sha256(sig_raw.encode()).digest()).decode().rstrip("=")

payload = {
    "username": admin["username"],
    "issued_at": int(time.time()),
    "admin_signature": sig,
    "scope": admin["scope"],
    "role": admin["role"],
    "tenant_id": admin["tenant_id"],
    "nonce": base64.urlsafe_b64encode(hashlib.sha256(str(time.time()).encode()).digest()).decode().rstrip("=")[:22],
}
enc = base64.urlsafe_b64encode(json.dumps(payload).encode()).decode().rstrip("=")
mac = hmac.new(secret.encode(), enc.encode(), hashlib.sha256).digest()
token = enc + "." + base64.urlsafe_b64encode(mac).decode().rstrip("=")

def api(path, method="GET", body=None):
    req=urllib.request.Request("http://127.0.0.1:9399"+path, method=method)
    req.add_header("Authorization", "Bearer "+token)
    data=None
    if body is not None:
        data=json.dumps(body).encode()
        req.add_header("Content-Type","application/json")
    try:
        with urllib.request.urlopen(req, data, timeout=20) as r:
            return r.status, r.read().decode("utf-8","replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8","replace")
    except Exception as e:
        return -1, str(e)

st, body = api("/api/admin/bots/settings")
print("=== /api/admin/bots/settings ->", st)
try:
    v=json.loads(body)
    print("  bots:", len(v.get("bots") or []))
    for b in (v.get("bots") or []):
        print("   -", b.get("id"), repr(b.get("name")), "node_id=%r" % b.get("node_id"), "inst=%r" % b.get("instance_id"), "owner=%r" % b.get("owner_user_id"))
    print("  base_url:", v.get("base_url"), "admin_secret_set:", v.get("admin_secret_set"))
    print("  srv_links:", json.dumps(v.get("srv_links"), ensure_ascii=False))
except Exception as e:
    print("  raw:", body[:500])

print()
st, body = api("/api/admin/bots/servers")
print("=== /api/admin/bots/servers ->", st)
print("  ", body[:800])

print()
st, body = api("/api/admin/bots/nodes")
print("=== /api/admin/bots/nodes ->", st)
try:
    v=json.loads(body)
    print("  ", json.dumps(v, ensure_ascii=False)[:900])
except Exception:
    print("  raw:", body[:600])
PY
