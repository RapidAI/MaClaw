import json, re
d = json.load(open(r"F:\workprj\MaClaw\build\exp3.json", encoding="utf-8"))
found = {}
def walk(o, path=""):
    if isinstance(o, dict):
        for k, v in o.items():
            if isinstance(v, (dict, list)):
                walk(v, path + "/" + str(k))
            else:
                found[path + "/" + str(k)] = v
    elif isinstance(o, list):
        for i, v in enumerate(o):
            walk(v, path + "[%d]" % i)
walk(d)
keys = [k for k in found if re.search(r"llm|provider|role|model|hub", k, re.I)]
print("matched keys:", len(keys))
for k in sorted(keys):
    v = str(found[k])
    if re.search(r"key|secret|token|password", k, re.I):
        v = "<redacted len=%d>" % len(v)
    if len(v) > 260:
        v = v[:260] + "..."
    print(" ", k, "=", v)
