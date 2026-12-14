import json, io, os, re, collections
D = r"D:\workprj\aicoder\experiments\intent_decision\data"
rows = [json.loads(l) for l in io.open(os.path.join(D, "synth.jsonl"), encoding="utf-8")]
ORDER = re.compile(r"^(帮我|给我|生成|部署|清理|删除|安装|写|做|搞|弄|重新|再|把|去|买|发|画|开发|查|查询|下载|上传|整理)")
st = [r for r in rows if r["action"] == "status"]
bad = [r for r in st if ORDER.match(r["text"])]
print("status rows:", len(st), " order-looking:", len(bad), " %.0f%%" % (100.0*len(bad)/max(1,len(st))))
for r in bad[:8]:
    print("   ", r["text"][:40])
print()
for a in ["supplement","correction","control","new","chat"]:
    sel = [r for r in rows if r["action"] == a]
    bad2 = [r for r in sel if ORDER.match(r["text"])]
    print("  %-11s n=%4d order-looking %4d (%.0f%%)" % (a, len(sel), len(bad2), 100.0*len(bad2)/max(1,len(sel))))
print()
# how many status rows are order-looking per source corpus
print("sample status rows:")
for r in st[:10]:
    print("   ", r["text"][:44])
