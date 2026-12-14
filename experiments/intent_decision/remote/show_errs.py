import json, io, collections
p = r"D:\workprj\aicoder\experiments\intent_decision\artifacts\sweep10\report_w1.json"
j = json.load(io.open(p, encoding="utf-8"))
by = collections.defaultdict(list)
for e in j["errors"]:
    by[(e["gold"], e["pred"])].append(e)
for k in sorted(by, key=lambda k: -len(by[k])):
    print("== %s -> %s (%d)" % (k[0], k[1], len(by[k])))
    for e in by[k]:
        print("    conf=%.3f amb=%-5s %s" % (e["conf"], e["ambiguous"], (e.get("text") or "")[:60]))
