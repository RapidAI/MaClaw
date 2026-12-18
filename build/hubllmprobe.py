import sqlite3, json, urllib.request, time

db = r"C:\Users\ma139\.maclaw\config.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\", "/"), uri=True)
con.text_factory = str
cfg = {k: v for k, v, _ in con.execute('select key, value_json, updated_at from config_entries')}
con.close()
hub = json.loads(cfg["remote_hub_url"]).strip('"')
tok = json.loads(cfg["remote_viewer_token"]).strip('"')

def post(path, body, timeout=45):
    data = json.dumps(body).encode()
    req = urllib.request.Request(hub + path, data=data, method="POST",
        headers={"Authorization": "Bearer " + tok, "Content-Type": "application/json", "Accept": "application/json"})
    t0 = time.time()
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, time.time() - t0, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, time.time() - t0, e.read().decode("utf-8", "replace")[:900]
    except Exception as e:
        return 0, time.time() - t0, "ERR " + str(e)

print("--- models list ---")
req = urllib.request.Request(hub + "/api/llm/v1/models", headers={"Authorization": "Bearer " + tok})
try:
    with urllib.request.urlopen(req, timeout=30) as r:
        print(r.status, r.read().decode("utf-8", "replace")[:1200])
except urllib.error.HTTPError as e:
    print(e.code, e.read().decode("utf-8", "replace")[:800])
except Exception as e:
    print("ERR", e)

for model in ["auto", "vendor/deepseek-v4-flash", "deepseek-v4-flash"]:
    st, dt, body = post("/api/llm/v1/chat/completions", {
        "model": model,
        "messages": [{"role": "user", "content": "reply with the single word: pong"}],
        "max_tokens": 16,
    })
    print("=" * 74)
    print("model=%s -> status=%s in %.2fs" % (model, st, dt))
    print(body[:900])
