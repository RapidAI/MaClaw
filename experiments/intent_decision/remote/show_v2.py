import io, json, collections
p = r"D:\workprj\aicoder\experiments\intent_decision\artifacts\v2_pis0.log"
txt = io.open(p, encoding="utf-8", errors="replace").read()
i = txt.find('{\n  "n"')
print("json start:", i)
if i >= 0:
    body = txt[i:]
    dec = json.JSONDecoder()
    try:
        j, end = dec.raw_decode(body)
        print("act=%.4f slot=%.4f fixed=%.4f abl=%.4f ece=%s T=%s" % (
            j["act_acc"], j["slot_acc"], j["fixed_acc"], j["ablated_acc"], j["ece"], j["temperature"]))
        print("op:", json.dumps(j.get("operating_point"), ensure_ascii=False))
        print("errors:", len(j["errors"]), "amb:", j["error_ambiguous"], "clear:", j["error_clear"])
        print("pairs:", dict(collections.Counter((e["gold"], e["pred"]) for e in j["errors"])))
        print("per_class:", json.dumps(j["per_class"]["dynamic"], ensure_ascii=False))
        print("curve sample:", json.dumps(dict(list(j["abstain_curve"].items())[:8]), ensure_ascii=False))
    except Exception as e:
        print("parse fail:", e)
        print(repr(body[:300]))
print("--- tail ---")
print(txt[-1200:])
