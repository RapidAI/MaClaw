import json, os, re

d = r"F:\workprj\MaClaw\build\pr"
for fn in sorted(os.listdir(d)):
    j = json.load(open(os.path.join(d, fn), encoding="utf-8"))
    print("=" * 80)
    print(fn, j["commit"]["message"].split(chr(10))[0])
    for f in j.get("files", []):
        patch = f.get("patch") or ""
        if "开工" in patch or "记着" in patch:
            print("  FILE:", f["filename"])
            for line in patch.split(chr(10)):
                if "开工" in line or "记着" in line:
                    print("   |", line[:220])
