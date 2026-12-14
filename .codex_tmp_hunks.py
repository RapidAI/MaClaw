
import subprocess, re, json, os
def hunks(path):
    d = subprocess.run(["git","diff","HEAD","--",path],capture_output=True,text=True,encoding="utf-8",errors="replace").stdout
    lines = d.split("
")
    hdr=[]; hs=[]; cur=None
    for ln in lines:
        if ln.startswith("@@"):
            if cur is not None: hs.append(cur)
            cur=[ln]
        elif cur is not None:
            cur.append(ln)
        else:
            hdr.append(ln)
    if cur is not None: hs.append(cur)
    return hdr, hs
for p in ["guiapp/app.go","corelib/app_config.go"]:
    hdr,hs = hunks(p)
    print("==",p,"hunks:",len(hs))
    for i,h in enumerate(hs):
        print("  [%d] %s | +%d -%d" % (i, h[0], sum(1 for x in h[1:] if x.startswith("+")), sum(1 for x in h[1:] if x.startswith("-"))))
        for x in h[1:]:
            if x.startswith("+") or x.startswith("-"):
                print("       ", x[:100])

