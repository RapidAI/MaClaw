import json, re
d = json.load(open(r"F:\workprj\MaClaw\build\appcfg.json", encoding="utf-8"))
def scrub(o):
    if isinstance(o, dict):
        out = {}
        for k, v in o.items():
            if re.search(r"(key|secret|token|password)$", k, re.I) and isinstance(v, str) and v:
                out[k] = "<present len=%d>" % len(v)
            else:
                out[k] = scrub(v)
        return out
    if isinstance(o, list):
        return [scrub(x) for x in o]
    return o
print(json.dumps(scrub(d), ensure_ascii=False, indent=2)[:6000])
