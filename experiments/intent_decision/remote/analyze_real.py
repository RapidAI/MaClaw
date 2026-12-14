import json, io, collections, os
D = r"D:\workprj\aicoder\experiments\intent_decision\data"
rows = [json.loads(l) for l in io.open(os.path.join(D, "instances.jsonl"), encoding="utf-8")]
real = [r for r in rows if r.get("source") == "real" and r.get("primary") == 1]
print("real primary rows:", len(real))
ct = collections.Counter((bool(r["state"]), r["gold"]) for r in real)
print()
print("=== (has_running_task, gold) ===")
for k in sorted(ct, key=lambda x: (not x[0], x[1])):
    print("  has_task=%-5s gold=%-10s %d" % (k[0], k[1], ct[k]))
print()
print("=== rows WITH a task running ===")
for r in real:
    if r["state"]:
        print("  [%-9s] %s" % (r["gold"], r["text"][:60]))
print()
print("=== rows WITHOUT a task running ===")
for r in real:
    if not r["state"]:
        print("  [%-9s] %s" % (r["gold"], r["text"][:60]))
