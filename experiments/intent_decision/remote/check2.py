import json, io, os, collections
D = r"D:\workprj\aicoder\experiments\intent_decision\data"
pv = [json.loads(l) for l in io.open(os.path.join(D, "prev_texts.jsonl"), encoding="utf-8")]
ids = [r["id"] for r in pv]
print("prev_texts:", len(ids), " with u-prefix:", sum(1 for i in ids if i.startswith("u")))
print("sample:", ids[:5], [i for i in ids if i.startswith("u")][:5])
inst = [json.loads(l) for l in io.open(os.path.join(D, "instances.jsonl"), encoding="utf-8")]
real = [r for r in inst if r.get("source") == "real"]
have = set(ids)
print("real instances with prev:", sum(1 for r in real if r.get("prev")))
print("  ... of those, the prev text is in prev_texts:", sum(1 for r in real if r.get("prev") in have))
prim = [r for r in real if r.get("primary")]
print("primary real rows:", len(prim), "with prev:", sum(1 for r in prim if r.get("prev")))
c = collections.Counter((r["gold"], bool(r.get("prev"))) for r in prim)
for k in sorted(c, key=str):
    print("   gold=%-11s prev=%-5s %d" % (k[0], k[1], c[k]))
print()
synth = [json.loads(l) for l in io.open(os.path.join(D, "synth.jsonl"), encoding="utf-8")]
print("synth rows:", len(synth), dict(collections.Counter(r["action"] for r in synth)))
print("hard:", sum(1 for r in synth if r.get("hard")))
ex = [r for r in synth if r["action"] == "supplement"][:6]
for r in ex:
    print("  supplement |", r["text"][:34], "| task:", r["task"][:30])
