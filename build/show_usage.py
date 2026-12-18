import sqlite3, json, collections, datetime

db = r"C:\Users\ma139\.maclaw\config.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\", "/"), uri=True)
con.text_factory = str
cfg = {k: v for k, v, _ in con.execute('select key, value_json, updated_at from config_entries')}
con.close()

for key in ("llm_token_usage", "llm_token_usage_by_day"):
    raw = cfg.get(key)
    if not raw:
        continue
    try:
        d = json.loads(raw)
    except Exception:
        print(key, "unparsable"); continue
    print("=" * 70)
    print(key, "type:", type(d).__name__, "top keys:", list(d.keys())[:12] if isinstance(d, dict) else len(d))
    if isinstance(d, dict):
        days = d.get("days") if isinstance(d.get("days"), dict) else d
        for day, val in list(days.items())[-3:] if isinstance(days, dict) else []:
            s = json.dumps(val, ensure_ascii=False)
            print("  ", day, "->", s[:600])
