set -u
python3 - <<'PY'
import sqlite3, json, hmac, hashlib, base64, time, secrets, urllib.request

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
print("secret len:", len(secret or ""))

# adminTokenSignature: find how it is computed in Go
# try: sha256 of id|username|scope|tenant|role
import hashlib as hl
cols=[c[1] for c in cur.execute("PRAGMA table_info(admin_users)").fetchall()]
row=cur.execute("SELECT * FROM admin_users WHERE scope='tenant' AND tenant_id='tenant_default'").fetchone()
admin=dict(zip(cols,row))
print("admin:", {k:v for k,v in admin.items() if k!='password_hash'})

def b64(b):
    return base64.urlsafe_b64encode(b).decode().rstrip("=")

def sign_token(admin, secret):
    # candidate signatures
    cands={}
    ident = admin["id"]
    for name, s in [
        ("id", ident),
        ("id_username", ident+"|"+admin["username"]),
        ("username_scope_tenant", "%s|%s|%s" % (admin["username"], admin["scope"], admin["tenant_id"])),
        ("id_scope_tenant", "%s|%s|%s" % (ident, admin["scope"], admin["tenant_id"])),
    ]:
        cands[name]=hl.sha256(s.encode()).hexdigest()
    return cands

print("candidate sigs:", json.dumps(sign_token(admin, secret), indent=1))
PY
