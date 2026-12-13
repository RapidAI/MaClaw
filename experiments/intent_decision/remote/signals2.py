import json, io, os, base64, struct, collections, statistics
D = r"D:\workprj\aicoder\experiments\intent_decision\data"
def load(p):
    out = {}
    for line in io.open(p, encoding="utf-8"):
        line = line.strip()
        if not line: continue
        r = json.loads(line)
        buf = base64.b64decode(r["vec"])
        out[r["id"]] = struct.unpack("<%df" % (len(buf)//4), buf)
    return out
uvec = load(os.path.join(D, "utt_vecs.jsonl"))
unone = load(os.path.join(D, "utt_vecs_none.jsonl"))
tvec = load(os.path.join(D, "task_vecs.jsonl"))
def cos(a,b):
    s = 0.0
    for x,y in zip(a,b): s += x*y
    return s
inst = [json.loads(l) for l in io.open(os.path.join(D,"instances.jsonl"), encoding="utf-8")]
real = [r for r in inst if r.get("source")=="real"]
prim = [r for r in real if r.get("primary")]
def stats(name, sel):
    cp = [cos(uvec[r["utt"]], unone[r["prev"]]) for r in sel if r.get("prev") and r["prev"] in unone and r["utt"] in uvec]
    mc = []
    for r in sel:
        u = uvec.get(r["utt"])
        if not u: continue
        best = 0.0
        for t in (r.get("state") or []):
            v = tvec.get(t)
            if v:
                c = cos(u,v)
                if c > best: best = c
        mc.append(best)
    print("  %-34s n=%3d  cos_prev n=%3d mean=%.3f p10=%.3f p50=%.3f p90=%.3f | max_cos mean=%.3f" % (
        name, len(sel), len(cp), statistics.mean(cp) if cp else float("nan"),
        sorted(cp)[int(len(cp)*0.1)] if cp else float("nan"),
        statistics.median(cp) if cp else float("nan"),
        sorted(cp)[int(len(cp)*0.9)] if cp else float("nan"),
        statistics.mean(mc) if mc else float("nan")))
print("== primary real rows ==")
for g in ["task","smalltalk","supplement","correction","control"]:
    stats(g, [r for r in prim if r["gold"]==g])
print()
print("== counterfactual rows (a fresh order while a task runs) ==")
cf = [r for r in real if not r.get("primary") and r["gold"]=="task"]
stats("new (counterfactual)", cf)
