import json, io, os, sys, collections
d = sys.argv[1] if len(sys.argv) > 1 else r"D:\workprj\aicoder\experiments\intent_decision\artifacts"
rows = []
for name in sorted(os.listdir(d)):
    if not name.startswith("report_") or not name.endswith(".json"):
        continue
    try:
        j = json.load(io.open(os.path.join(d, name), encoding="utf-8"))
    except Exception:
        continue
    c = j.get("config", {})
    op = j.get("operating_point", {})
    errs = j.get("errors", [])
    pairs = collections.Counter((e["gold"], e["pred"]) for e in errs)
    rows.append((j.get("act_acc", 0), name[7:-5], j.get("clear_acc"), j.get("fixed_acc"),
                 j.get("ablated_acc"), j.get("linear_acc"), j.get("ece"), j.get("temperature"),
                 op.get("tau"), op.get("coverage"), op.get("accepted_acc"),
                 c.get("seed"), c.get("real_weight"), c.get("cf_weight"), c.get("balance"),
                 c.get("synth_mix"), len(errs), pairs))
rows.sort(reverse=True)
print("%-10s %6s %6s %6s %6s %6s %6s %6s %5s %5s %6s %4s %4s %4s %4s %4s %4s" % (
    "run","act","clear","fixed","abl","linear","ece","T","tau","cov","acc@tau","seed","rw","cf","bal","mix","err"))
for r in rows:
    print("%-10s %6.4f %6s %6.4f %6.4f %6.4f %6s %6s %5s %5s %6s %4s %4s %4s %4s %4s %4d" % (
        r[1], r[0], r[2], r[3], r[4], r[5], r[6], r[7], r[8], r[9], r[10], r[11], r[12], r[13], r[14], r[15], r[16]))
best = rows[0] if rows else None
if best:
    print()
    print("best:", best[1], "act=%.4f" % best[0], "errors:", best[17].most_common())
