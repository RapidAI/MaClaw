import io, json, os, collections

DATA = r"D:\workprj\aicoder\experiments\intent_decision\data"
OLD = os.path.join(DATA, "synth.jsonl")
NEW = os.path.join(DATA, "synth3.jsonl")
NEW2 = os.path.join(DATA, "synth4.jsonl")
NEW3 = os.path.join(DATA, "synth5.jsonl")
OUT = os.path.join(DATA, "synth_merged.jsonl")

def read(p):
    if not os.path.exists(p):
        return []
    out = []
    with io.open(p, encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if line:
                try:
                    out.append(json.loads(line))
                except Exception:
                    pass
    return out

rows = read(OLD) + read(NEW) + read(NEW2) + read(NEW3)
print("read:", len(rows))
seen = set()
out = []
for r in rows:
    t = (r.get("text") or "").strip()
    a = (r.get("action") or "").strip()
    if not t or not a:
        continue
    k = (t, a)
    if k in seen:
        continue
    seen.add(k)
    out.append({"text": t, "action": a, "task": (r.get("task") or "").strip(), "hard": int(r.get("hard", 0))})
with io.open(OUT, "w", encoding="utf-8") as f:
    for r in out:
        f.write(json.dumps(r, ensure_ascii=False) + "\n")
print("wrote", len(out), "->", OUT)
print("by action:", dict(collections.Counter(r["action"] for r in out)))
print("distinct tasks:", len({r["task"] for r in out if r["task"]}))
print("hard rows:", sum(1 for r in out if r["hard"]))
