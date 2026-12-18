import json, os

d = r"F:\workprj\MaClaw\build\pr"
for sha in ["714792195", "3cd0be913", "4e862717b", "222326cc4", "7e6375b25"]:
    p = os.path.join(d, sha + ".json")
    if not os.path.exists(p):
        print("missing", p); continue
    j = json.load(open(p, encoding="utf-8"))
    print("=" * 90)
    print(sha, j["commit"]["message"].split(chr(10))[0])
    body = j["commit"]["message"].split(chr(10))
    print("body:", " / ".join(body[1:8])[:900])
    for f in j.get("files", []):
        print("  FILE:", f["filename"], "+%s/-%s" % (f.get("additions"), f.get("deletions")))
