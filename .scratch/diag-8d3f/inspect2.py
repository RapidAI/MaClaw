import json, io, re, sys, collections
p = sys.argv[1]
d = json.load(io.open(p, encoding="utf-8"))
a = d["entries"][2]["content"]
print("len", len(a))
print("HEAD 800:", repr(a[:800]))
print("TAIL 4000:", repr(a[-4000:]))
c = collections.Counter(re.findall(r"<[^>]{1,80}>", a))
print("token-like patterns top 20:")
for k, v in c.most_common(20):
    print(repr(k), v)
# strip repeated placeholder tokens
s = re.sub(r"<\|place_holder_mm_span_0442\|>", "", a).strip()
print("after strip placeholder len", len(s))
print("after strip head 3000:", s[:3000])
print("after strip tail 3000:", s[-3000:])
# look for other placeholder markers
ph = collections.Counter(re.findall(r"<\|[a-zA-Z0-9_]+\|>", a))
print("placeholder counts:", ph.most_common(20))
