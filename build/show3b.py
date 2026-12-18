import json, os, re

j = json.load(open(r"F:\workprj\MaClaw\build\pr\3b4b02e16.json", encoding="utf-8"))
print(j["commit"]["message"][:3000])
for f in j.get("files", []):
    print("FILE:", f["filename"], "+%s/-%s" % (f.get("additions"), f.get("deletions")))
