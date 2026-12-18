import sqlite3, json, datetime, sys
c = sqlite3.connect(r'file:C:\Users\ma139\.maclaw\data\sessions\sessions.db?mode=ro', uri=True)
tid = [r[0] for r in c.execute("select tab_id from tab_sessions where project_path like '%1796956980401706900'")]
print('tab', tid)
if not tid: sys.exit()
rows = list(c.execute('select message_id, payload_json from tab_conversation_messages where tab_id=? order by message_id', (tid[0],)))
print('n=', len(rows))
prev = None
for mid, pj in rows:
    p = json.loads(pj)
    ts = p.get('ts') or p.get('created_at') or p.get('timestamp')
    t = datetime.datetime.fromtimestamp(ts/1000).strftime('%m-%d %H:%M:%S') if isinstance(ts, (int, float)) else str(ts)
    gap = (ts - prev)/1000 if prev and isinstance(ts, (int, float)) else 0
    prev = ts if isinstance(ts, (int, float)) else prev
    print(mid[:20], t, f'{gap:8.1f}s', p.get('role'), (p.get('content') or '').replace(chr(10), ' ')[:70])
