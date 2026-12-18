set -u
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
raw=cur.execute("SELECT value_json FROM system_settings WHERE key='bot_management'").fetchone()[0]
rec=json.loads(raw)
print("bots field:", json.dumps(rec.get("bots"), ensure_ascii=False)[:400])
print("owner_bot_llms keys:", list((rec.get("owner_bot_llms") or {}).keys()))
print("primary_bot:", json.dumps(rec.get("primary_bot"), ensure_ascii=False))
print("desktop.pins:", json.dumps((rec.get("desktop") or {}).get("pins"), ensure_ascii=False))
print("desktop keys:", list((rec.get("desktop") or {}).keys()))
sr=(rec.get("desktop") or {}).get("server_run_claims") or {}
print("server_run_claims count:", len(sr))
for k in list(sr)[:6]:
    print("   ", k)
print()
print("=== principals full (3) ===")
for p in (rec.get("principals") or []):
    print(json.dumps(p, ensure_ascii=False)[:400])
PY
