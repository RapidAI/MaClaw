import json, io, os, collections
D = r"D:\workprj\aicoder\experiments\intent_decision\data"
inst = [json.loads(l) for l in io.open(os.path.join(D, "instances.jsonl"), encoding="utf-8")]
real = [r for r in inst if r.get("source") == "real"]
print("real instances:", len(real))
print("with prev:", sum(1 for r in real if r.get("prev")))
print("sample prev values:", [r.get("prev") for r in real[:12]])
pv = [r for r in real if r.get("prev")]
print("primary-with-prev:", sum(1 for r in pv if r.get("primary")))
golds = collections.Counter((r["gold"], bool(r.get("prev")), bool(r.get("primary"))) for r in real)
for k in sorted(golds, key=str):
    print("  gold=%-11s has_prev=%-5s primary=%-5s -> %d" % (k[0], k[1], k[2], golds[k]))
print()
for f in ["prev_texts.jsonl", "utt_vecs_none.jsonl", "seed.jsonl"]:
    p = os.path.join(D, f)
    if not os.path.exists(p):
        print(f, "MISSING"); continue
    n = 0; sample = []
    for line in io.open(p, encoding="utf-8"):
        line = line.strip()
        if not line: continue
        r = json.loads(line); n += 1
        if len(sample) < 3: sample.append(r.get("id") or r.get("utt"))
    print(f, "rows:", n, "sample ids:", sample)
