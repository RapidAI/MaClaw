set -u
python3 - <<'PY'
import sqlite3, json, urllib.request, urllib.error, socket, subprocess

DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
rec=json.loads(cur.execute("SELECT value_json FROM system_settings WHERE key='bot_management'").fetchone()[0])
secret=(rec.get("admin_secret") or "").strip()
base=(rec.get("base_url") or "").strip()
link=[l for l in (rec.get("srv_links") or []) if l.get("id")=="srv_f76660f28719ed88"]
link_secret=(link[0].get("admin_secret") or "").strip() if link else ""
link_base=(link[0].get("base_url") or "").strip() if link else ""
print("record base_url:", base, "admin_secret set:", bool(secret))
print("srv_link base_url:", link_base, "admin_secret set:", bool(link_secret))
print("secrets equal:", secret == link_secret)

print()
print("=== DNS ===")
for h in ("maclawsrv.maclaw.top",):
    try:
        print(h, "->", sorted(set(i[4][0] for i in socket.getaddrinfo(h, 443, proto=socket.IPPROTO_TCP))))
    except Exception as e:
        print(h, "ERR", e)

def probe(url, sec, label):
    for path in ("/version", "/api/v1/instances"):
        req=urllib.request.Request(url.rstrip("/")+path, method="GET")
        req.add_header("X-MaClaw-Admin-Secret", sec)
        try:
            with urllib.request.urlopen(req, timeout=15) as r:
                body=r.read().decode("utf-8","replace")
                print("  %-22s %-22s -> %s %s" % (label, path, r.status, body[:160].replace("\n"," ")))
        except urllib.error.HTTPError as e:
            body=e.read().decode("utf-8","replace")
            print("  %-22s %-22s -> %s %s" % (label, path, e.code, body[:160].replace("\n"," ")))
        except Exception as e:
            print("  %-22s %-22s -> ERR %s %s" % (label, path, type(e).__name__, str(e)[:80]))

print()
print("=== probe public srv ===")
probe(link_base, link_secret, "pub-srv-link")
probe(link_base, secret, "pub-record-secret")
probe("http://127.0.0.1:18080", secret, "local-18080")
PY
