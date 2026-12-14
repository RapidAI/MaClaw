import io, json, os, collections

DATA = r"D:\workprj\aicoder\experiments\intent_decision\data"
OLD = os.path.join(DATA, "synth.jsonl")
NEW = os.path.join(DATA, "synth3.jsonl")
NEW2 = os.path.join(DATA, "synth4.jsonl")
NEW3 = os.path.join(DATA, "synth5.jsonl")
NEW4 = os.path.join(DATA, "synth6.jsonl")
NEW5 = os.path.join(DATA, "synth6b.jsonl")
NEW6 = os.path.join(DATA, "synth7.jsonl")
NEW7 = os.path.join(DATA, "synth7b.jsonl")
OUT = os.path.join(DATA, "synth_merged.jsonl")

# The fourth pass asked for four groups in one call and the teacher
# answered with the first group and stopped, so its bound rows are all
# "supplement" and they drift into technical prose. Its fresh-order and
# small-talk rows came from a different prompt and are fine, so those
# are the only ones taken from it.
FOURTH_PASS = (NEW4, NEW5)

# The same sentence bound to DIFFERENT running tasks is the case the whole
# corpus is built for: the words do not change, the state does. So the
# merge keeps a few task variants of the same sentence instead of one -
# but only a few, or a short generic phrase ("生成pdf") turns into the
# same row twenty times and teaches nothing.
MAX_VARIANTS = 3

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
rows += read(NEW6) + read(NEW7)
for p in FOURTH_PASS:
    rows += [r for r in read(p) if r.get("action") in ("new", "chat")]
print("read:", len(rows))
seen = set()
variants = collections.Counter()
out = []
for r in rows:
    t = (r.get("text") or "").strip()
    a = (r.get("action") or "").strip()
    if not t or not a:
        continue
    task = (r.get("task") or "").strip()
    k = (t, a, task)
    if k in seen:
        continue
    ka = (t, a)
    if variants[ka] >= MAX_VARIANTS:
        continue
    variants[ka] += 1
    seen.add(k)
    out.append({"text": t, "action": a, "task": task, "hard": int(r.get("hard", 0))})
with io.open(OUT, "w", encoding="utf-8") as f:
    for r in out:
        f.write(json.dumps(r, ensure_ascii=False) + "\n")
print("wrote", len(out), "->", OUT)
print("by action:", dict(collections.Counter(r["action"] for r in out)))
print("distinct tasks:", len({r["task"] for r in out if r["task"]}))
print("sentences:", len({(r["text"], r["action"]) for r in out}))
print("hard rows:", sum(1 for r in out if r["hard"]))
