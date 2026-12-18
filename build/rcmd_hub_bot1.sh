set -u
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
raw=cur.execute("SELECT value_json FROM system_settings WHERE key='bot_management:conv:u_1774953507292043644'").fetchone()[0]
rec=json.loads(raw)
entries=rec.get("entries") or []
print("entries:", len(entries))
hits=[e for e in entries if "bot_2fab545e2bf15074" in json.dumps(e, ensure_ascii=False)]
print("hits:", len(hits))
for e in hits[-3:]:
    print(json.dumps(e, ensure_ascii=False)[:900])
    print("---")
print()
print("head:", json.dumps(rec.get("head"), ensure_ascii=False)[:400])
PY
