import sqlite3, json, urllib.request, time

db = r"C:\Users\ma139\.maclaw\config.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\", "/"), uri=True)
con.text_factory = str
cfg = {k: v for k, v, _ in con.execute('select key, value_json, updated_at from config_entries')}
con.close()

def s(k):
    v = cfg.get(k)
    if v is None:
        return ""
    try:
        return json.loads(v)
    except Exception:
        return str(v)

url = (s("maclaw_llm_url") or "").strip()
key = (s("maclaw_llm_key") or "").strip()
model = (s("maclaw_llm_model") or "").strip()
print("local GUI LLM url=%s model=%s key_len=%d key_set=%s" % (url, model, len(key), bool(key)))
if not url or not key:
    print("no local llm config found; keys present:", [k for k in cfg if "llm" in k.lower()][:20])
else:
    body = json.dumps({
        "model": model,
        "messages": [{"role": "user", "content": "say pong"}],
        "max_tokens": 16,
    }).encode()
    req = urllib.request.Request(url.rstrip("/") + "/chat/completions", data=body, method="POST",
        headers={"Content-Type": "application/json", "Authorization": "Bearer " + key})
    t0 = time.time()
    try:
        with urllib.request.urlopen(req, timeout=40) as r:
            txt = r.read().decode("utf-8", "replace")
            print("DIRECT FROM THIS PC -> HTTP %s in %.2fs" % (r.status, time.time() - t0))
            print(txt[:400])
    except urllib.error.HTTPError as e:
        print("DIRECT FROM THIS PC -> HTTP %s in %.2fs" % (e.code, time.time() - t0))
        print(e.read().decode("utf-8", "replace")[:400])
    except Exception as e:
        print("DIRECT FROM THIS PC -> ERR in %.2fs: %s" % (time.time() - t0, e))
