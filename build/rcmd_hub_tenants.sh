set -u
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
print("=== tenants ===")
for r in cur.execute("SELECT * FROM tenants").fetchall():
    print("  ", r)
print()
print("=== admin_users ===")
cols=[c[1] for c in cur.execute("PRAGMA table_info(admin_users)").fetchall()]
print("cols:", cols)
for r in cur.execute("SELECT * FROM admin_users").fetchall():
    d=dict(zip(cols,r))
    for k in list(d):
        if "token" in k.lower() or "secret" in k.lower() or "hash" in k.lower() or "password" in k.lower():
            d[k] = "<len=%d>" % len(str(d[k] or ""))
    print("  ", d)
print()
print("=== tenant_settings schema ===")
cols=[c[1] for c in cur.execute("PRAGMA table_info(tenant_settings)").fetchall()]
print("cols:", cols)
for r in cur.execute("SELECT * FROM tenant_settings").fetchall():
    d=dict(zip(cols,r))
    for k in list(d):
        if isinstance(d[k], str) and len(d[k])>120:
            d[k]="<len=%d>"%len(d[k])
    print("  ", d)
PY
