import json, io, collections
rows = [json.loads(l) for l in io.open(r"D:\workprj\aicoder\experiments\intent_decision\data\synth.jsonl", encoding="utf-8") if l.strip()]
print("rows", len(rows))
print(dict(collections.Counter(r["action"] for r in rows)))
tasks = [r["task"] for r in rows if r.get("task")]
print("distinct tasks:", len(set(tasks)))
for a in ["new","supplement","correction","control","status","chat"]:
    ex = [r for r in rows if r["action"] == a][:6]
    print("---", a)
    for r in ex:
        print("   ", r["text"][:46], "| task:", (r.get("task") or "")[:34])
