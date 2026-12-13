import json, io, os, base64, struct, collections, statistics
D = r"D:\workprj\aicoder\experiments\intent_decision\data"

def load_vectors(p):
    out = {}
    for line in io.open(p, encoding="utf-8"):
        line = line.strip()
        if not line: continue
        r = json.loads(line)
        buf = base64.b64decode(r["vec"])
        out[r["id"]] = struct.unpack("<%df" % (len(buf)//4), buf)
    return out

uvec = load_vectors(os.path.join(D, "utt_vecs.jsonl"))
unone = load_vectors(os.path.join(D, "utt_vecs_none.jsonl"))
tvec = load_vectors(os.path.join(D, "task_vecs.jsonl"))

def cos(a, b):
    s = 0.0
    for x, y in zip(a, b):
        s += x * y
    return s

inst = [json.loads(l) for l in io.open(os.path.join(D, "instances.jsonl"), encoding="utf-8")]
real = [r for r in inst if r.get("source") == "real"]
by_utt = collections.defaultdict(list)
for r in real:
    by_utt[r["idx"]].append(r)

def prev_of(r):
    # the trainer's rule: the previous turn vector, else the task title vector
    return None

rows = []
for idx, group in by_utt.items():
    u = uvec.get(group[0]["utt"])
    if u is None: continue
    for r in group:
        state = r.get("state") or []
        maxcos = 0.0
        for t in state:
            v = tvec.get(t)
            if v is not None:
                c = cos(u, v)
                if c > maxcos: maxcos = c
        # prev vector: the real corpus stores the previous utterance id in "prev"
        pv = None
        pid = r.get("prev") or ""
        if pid:
            pv = unone.get(pid)
        cprev = cos(u, pv) if pv else None
        rows.append(dict(idx=idx, gold=r["gold"], prim=r.get("primary"), has_task=bool(state),
                         maxcos=maxcos, cprev=cprev, text=r.get("text","")))

print("== per class: the PRIMARY instance (the state the person really was in) ==")
for gold in ["task","smalltalk","supplement","correction","control"]:
    sel = [x for x in rows if x["gold"] == gold and x["prim"]]
    if not sel: continue
    mc = [x["maxcos"] for x in sel]
    cp = [x["cprev"] for x in sel if x["cprev"] is not None]
    print("  %-11s n=%3d  max_cos mean=%.3f min=%.3f max=%.3f | cos_prev n=%d mean=%.3f" % (
        gold, len(sel), statistics.mean(mc), min(mc), max(mc), len(cp),
        statistics.mean(cp) if cp else float("nan")))

print()
print("== the CONTINUATION rows (a task is running) vs the COUNTERFACTUAL new rows")
print("   (a real new order re-stated while some task is running) ==")
cont = [x for x in rows if x["gold"] in ("supplement","correction","control")]
cf   = [x for x in rows if x["gold"] == "task" and not x["prim"]]
def stat(name, sel):
    mc = [x["maxcos"] for x in sel]
    cp = [x["cprev"] for x in sel if x["cprev"] is not None]
    print("  %-28s n=%4d  max_cos mean=%.3f p10=%.3f p50=%.3f p90=%.3f | cos_prev n=%d mean=%.3f" % (
        name, len(sel), statistics.mean(mc), sorted(mc)[int(len(mc)*0.1)], statistics.median(mc),
        sorted(mc)[int(len(mc)*0.9)], len(cp), statistics.mean(cp) if cp else float("nan")))
stat("continuation (bound task)", cont)
stat("counterfactual new (random)", cf)

print()
print("== does max_cos separate the two? ==")
import bisect
thr = 0.45
hit_c = sum(1 for x in cont if x["maxcos"] >= thr)
hit_n = sum(1 for x in cf if x["maxcos"] >= thr)
print("  at max_cos >= %.2f : continuation %d/%d, counterfactual-new %d/%d" % (thr, hit_c, len(cont), hit_n, len(cf)))
for thr in (0.35, 0.40, 0.45, 0.50, 0.55, 0.60):
    hit_c = sum(1 for x in cont if x["maxcos"] >= thr)
    hit_n = sum(1 for x in cf if x["maxcos"] >= thr)
    print("   thr=%.2f  continuation %.3f  new %.3f" % (thr, hit_c/len(cont), hit_n/len(cf)))
