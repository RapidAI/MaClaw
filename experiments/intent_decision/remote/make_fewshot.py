import csv, io, json, os, random
rep = r"D:\workprj\aicoder\reports\intent_head_eval_2026-12-13\intent_head_eval_191.csv"
rows = list(csv.DictReader(io.open(rep, encoding="utf-8-sig", newline="")))
by = {}
for r in rows:
    g = (r["gold"] or "").strip()
    if r["kind"] == "user" and g:
        by.setdefault(g, []).append(r)
# short, representative examples per class: the style anchor
want = {"task": 8, "supplement": 8, "correction": 6, "control": 6, "smalltalk": 2}
rnd = random.Random(11)
shots = {}
for g, n in want.items():
    cand = [r for r in by.get(g, []) if len(r["text"]) <= 40 and r["text"].strip()]
    rnd.shuffle(cand)
    shots[g] = [r["text"].strip() for r in cand[:n]]
out = {"shots": shots,
       "real_tasks": sorted({r["session_id"].rsplit("-", 1)[0] for r in rows
                             if r["kind"] == "user" and "-" in r["session_id"]})[:60]}
d = r"D:\workprj\aicoder\experiments\intent_decision\remote"
os.makedirs(d, exist_ok=True)
io.open(os.path.join(d, "fewshot.json"), "w", encoding="utf-8").write(json.dumps(out, ensure_ascii=False, indent=1))
print(json.dumps(out["shots"], ensure_ascii=False, indent=1))
print("real task titles:", len(out["real_tasks"]))
for t in out["real_tasks"][:12]:
    print("  ", t)
