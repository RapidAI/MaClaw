import json, io
p = r"D:\workprj\aicoder\experiments\intent_decision\artifacts\head_w1.json"
j = json.load(io.open(p, encoding="utf-8"))
w = j["weight"]
print("feature:", j.get("feature"), "tau:", j.get("tau"), "T:", round(j.get("temperature",0),3))
print("bias:", [round(x,3) for x in w["bias"]])
for a, g in zip(j["actions"], w["gate"]):
    print("   %-11s gate=%s" % (a, [round(x,3) for x in g]))
