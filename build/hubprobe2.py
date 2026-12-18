import sqlite3, json, urllib.request, time

db = r"C:\Users\ma139\.maclaw\config.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\", "/"), uri=True)
con.text_factory = str
cfg = {k: v for k, v, _ in con.execute('select key, value_json, updated_at from config_entries')}
con.close()
hub = json.loads(cfg["remote_hub_url"]).strip('"')
tok = json.loads(cfg["remote_viewer_token"]).strip('"')

def post(path, body, timeout=60):
    data = json.dumps(body).encode()
    req = urllib.request.Request(hub + path, data=data, method="POST",
        headers={"Authorization": "Bearer " + tok, "Content-Type": "application/json"})
    t0 = time.time()
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, time.time() - t0, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, time.time() - t0, e.read().decode("utf-8", "replace")[:700]
    except Exception as e:
        return 0, time.time() - t0, "ERR " + str(e)

for model in ["official-low", "official-mid"]:
    st, dt, body = post("/api/llm/v1/chat/completions", {
        "model": model,
        "messages": [{"role": "user", "content": "say pong"}],
        "max_tokens": 16,
    })
    print("=" * 74)
    print("%s -> %s in %.2fs" % (model, st, dt))
    print(body[:600])
