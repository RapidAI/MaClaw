import json, os, re

d = r"F:\workprj\MaClaw\build\pr"
for sha in ["34ef68cb7", "11008c450", "4607b7be1", "abd7beba7"]:
    p = os.path.join(d, sha + ".json")
    j = json.load(open(p, encoding="utf-8"))
    print("=" * 90)
    print(sha, j["commit"]["message"].split(chr(10))[0])
    print("body:", " / ".join(j["commit"]["message"].split(chr(10))[1:6])[:600])
    for f in j.get("files", []):
        print("--- file:", f["filename"], "+%s/-%s" % (f.get("additions"), f.get("deletions")))
        patch = f.get("patch") or "(no patch)"
        print(patch[:7000])
