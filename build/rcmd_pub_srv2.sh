set -u
python3 - <<'PY'
import sqlite3, json, urllib.request, urllib.error

DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
rec=json.loads(cur.execute("SELECT value_json FROM system_settings WHERE key='bot_management'").fetchone()[0])
link=[l for l in (rec.get("srv_links") or []) if l.get("id")=="srv_f76660f28719ed88"][0]
base=link["base_url"].rstrip("/")
secret=link["admin_secret"]

def call(path, method="GET", body=None, hdr=None):
    req=urllib.request.Request(base+path, method=method)
    for k,v in (hdr or {}).items():
        req.add_header(k,v)
    data=None
    if body is not None:
        data=json.dumps(body).encode(); req.add_header("Content-Type","application/json")
    try:
        with urllib.request.urlopen(req, data, timeout=25) as r:
            return r.status, r.read().decode("utf-8","replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8","replace")
    except Exception as e:
        return -1, str(e)

# admin login on srv: POST /api/v1/admin/auth/login with the secret as password?
st, body = call("/api/v1/admin/auth/login", "POST", {"username":"admin","password":secret})
print("login(admin/secret) ->", st, body[:300])
if st == 200:
    tok=json.loads(body).get("token")
    print("token len:", len(tok or ""))
    st2, body2 = call("/api/v1/instances", hdr={"X-MaClaw-Admin-Secret": tok})
    print("instances ->", st2)
    try:
        v=json.loads(body2)
        items = v if isinstance(v,list) else (v.get("instances") or v.get("items") or [])
        print("count:", len(items))
        for it in items:
            meta=it.get("metadata") or {}
            print("  -", it.get("id"), repr(it.get("name")), "bot=%s" % meta.get("hub_bot_id"), "user=%s" % meta.get("hub_user_id"))
    except Exception as e:
        print("raw:", body2[:500])
PY
