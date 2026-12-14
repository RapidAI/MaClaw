import json, io, collections
p = r"D:\workprj\aicoder\experiments\intent_decision\artifacts\v2_pis0_report.json"
j = json.load(io.open(p, encoding="utf-8"))
print("n=%s clear=%s/%s" % (j["n"], j["clear_acc"], j["clear_n"]))
print("act=%.4f slot=%.4f fixed=%.4f ablated=%.4f linear=%.4f ece=%s T=%s" % (
    j["act_acc"], j["slot_acc"], j["fixed_acc"], j["ablated_acc"], j["linear_acc"], j["ece"], j["temperature"]))
print("operating_point:", json.dumps(j.get("operating_point"), ensure_ascii=False))
print("errors=%d amb=%d clear=%d" % (len(j["errors"]), j["error_ambiguous"], j["error_clear"]))
print("pairs:", dict(collections.Counter((e["gold"], e["pred"]) for e in j["errors"])))
print("dynamic per_class:", json.dumps(j["per_class"]["dynamic"], ensure_ascii=False))
print("fixed per_class:", json.dumps(j["per_class"]["fixed"], ensure_ascii=False))
c = j["abstain_curve"]
best = [(float(k), v) for k, v in c.items() if v["acc"] >= 0.95]
print("thresholds with acc>=0.95:", best[:8])
print("curve:", json.dumps(dict(list(c.items())[::6]), ensure_ascii=False))
