import json, io, collections, sys
p = sys.argv[1]
d = json.load(io.open(p, encoding="utf-8"))
for k in ["session_id","kind","start_time","end_time","provider","model","protocol","platform","experience_domain","status","runtime_status","iterations","hop_run"]:
    print(k, "=", d.get(k))
print("tools count", len(d.get("tools") or []))
print("tools:", json.dumps(d.get("tools"), ensure_ascii=False)[:1500])
e = d.get("entries")
print("entries type", type(e), "len", len(e) if hasattr(e, "__len__") else None)
if isinstance(e, list):
    c = collections.Counter((x.get("role"), x.get("type")) if isinstance(x, dict) else str(type(x)) for x in e)
    print("entry role/type counts:", c)
    print("keys sample:", list(e[0].keys()) if e and isinstance(e[0], dict) else None)
    for i, x in enumerate(e[:8]):
        s = json.dumps(x, ensure_ascii=False)
        print("--- FIRST", i, len(s), s[:1500])
    print("======== LAST ========")
    for i, x in enumerate(e[-10:]):
        s = json.dumps(x, ensure_ascii=False)
        print("--- LAST", i, len(s), s[:1500])
