set -u
python3 - <<'PY'
import sqlite3, json, hashlib, base64, hmac, time, os, urllib.request, urllib.error

DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()

def setting(key):
    r=cur.execute("SELECT value_json FROM system_settings WHERE key=?", (key,)).fetchone()
    if not r: return None
    try: return json.loads(r[0]).get("value")
    except Exception: return None

secret=setting("admin_token_secret")
cols=[c[1] for c in cur.execute("PRAGMA table_info(admin_users)").fetchall()]
row=cur.execute("SELECT * FROM admin_users WHERE scope='tenant' AND tenant_id='tenant_default'").fetchone()
admin=dict(zip(cols,row))
sig_raw="|".join([admin["password_hash"], admin["status"], admin["email"].lower().strip(), admin["scope"], admin["role"], admin["tenant_id"].strip()])
sig=base64.urlsafe_b64encode(hashlib.sha256(sig_raw.encode()).digest()).decode().rstrip("=")
payload={"username":admin["username"],"issued_at":int(time.time()),"admin_signature":sig,
         "scope":admin["scope"],"role":admin["role"],"tenant_id":admin["tenant_id"],
         "nonce":base64.urlsafe_b64encode(os.urandom(16)).decode().rstrip("=")}
enc=base64.urlsafe_b64encode(json.dumps(payload).encode()).decode().rstrip("=")
mac=hmac.new(secret.encode(), enc.encode(), hashlib.sha256).digest()
TOKEN=enc+"."+base64.urlsafe_b64encode(mac).decode().rstrip("=")

def api(path, method="GET", body=None):
    req=urllib.request.Request("http://127.0.0.1:9399"+path, method=method)
    req.add_header("Authorization","Bearer "+TOKEN)
    data=None
    if body is not None:
        data=json.dumps(body).encode(); req.add_header("Content-Type","application/json")
    try:
        with urllib.request.urlopen(req, data, timeout=30) as r:
            return r.status, r.read().decode("utf-8","replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8","replace")
    except Exception as e:
        return -1, str(e)

print("=== admin: bots/settings (roster) ===")
st, body = api("/api/admin/bots/settings")
v=json.loads(body)
print("  bots:", len(v.get("bots") or []), "grants:", len(v.get("grants") or []))
print("  grant details:", json.dumps(v.get("grants"), ensure_ascii=False)[:300])

print()
print("=== admin: bots/servers (targets) ===")
st, body = api("/api/admin/bots/servers")
print("  ", body[:400])

print()
print("=== admin: bots/nodes ===")
st, body = api("/api/admin/bots/nodes")
v=json.loads(body)
for n in v.get("nodes") or []:
    print("   node=%s name=%s online=%s srv_linked=%s srv_admin_ready=%s srv_active=%s pinned=%s" % (
        n.get("id"), n.get("name"), n.get("online"), n.get("srv_linked"), n.get("srv_admin_ready"), n.get("srv_active"), n.get("srv_pinned_users")))

print()
print("=== try move with a bot id that does not exist (expect 404) ===")
st, body = api("/api/admin/bots/bot_2fab545e2bf15074/move", "POST", {"node_id":"091b87794ad36187a8f1fe5cf35b1a13"})
print("  ", st, body[:300])
PY

