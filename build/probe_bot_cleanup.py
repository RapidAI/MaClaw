import sqlite3, json, urllib.request, sys

PROBE = "bot_3bb7d66aa604fea5"

db = r"C:\Users\ma139\.maclaw\config.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\", "/"), uri=True)
con.text_factory = str
cfg = {k: v for k, v, _ in con.execute("select key, value_json, updated_at from config_entries")}
con.close()
hub = json.loads(cfg["remote_hub_url"]).strip(chr(34))
tok = json.loads(cfg["remote_viewer_token"]).strip(chr(34))

def call(method, path):
    req = urllib.request.Request(hub + path, method=method, headers={"Authorization": "Bearer " + tok, "Accept": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=40) as r:
            return r.status, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")
    except Exception as e:
        return 0, "ERR " + str(e)

def show_bots(tag):
    st, body = call("GET", "/api/v1/bots")
    print("===== GET /api/v1/bots", tag, st)
    try:
        d = json.loads(body)
        q = d.get("desktop_quota") or {}
        print("default_node_id  =", q.get("default_node_id"))
        print("default_node_name=", q.get("default_node_name"))
        for b in (d.get("items") or []):
            print("bot:", b.get("id"), "|", b.get("name"), "| node_id=", b.get("node_id"), "| instance=", b.get("instance_id"))
    except Exception as e:
        print("parse err", e, body[:300])

st, body = call("GET", "/api/v1/bots/runtime-nodes")
print("===== GET /api/v1/bots/runtime-nodes", st)
print(body[:600])

show_bots("before")

st, body = call("DELETE", "/api/v1/bots/" + PROBE)
print("===== DELETE /api/v1/bots/" + PROBE, st)
print(body[:300])

show_bots("after")

st, body = call("GET", "/api/v1/bots/runtime-nodes")
print("===== GET /api/v1/bots/runtime-nodes (after)", st)
print(body[:600])
