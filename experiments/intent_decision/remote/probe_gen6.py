# -*- coding: utf-8 -*-
import json, sys, urllib.request
sys.path.insert(0, "/home/znsoft/id_data")
import gen_synth5 as g

def raw(prompt, max_tokens, extra=None):
    body = {"model": g.MODEL,
            "messages": [{"role": "user", "content": prompt}],
            "max_tokens": max_tokens, "temperature": 1.0}
    if extra:
        body.update(extra)
    req = urllib.request.Request(g.ENDPOINT, data=json.dumps(body).encode("utf-8"),
                                 headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=600) as resp:
        r = json.loads(resp.read().decode("utf-8"))
    ch = r["choices"][0]
    return ch["message"]["content"], ch.get("finish_reason"), r["usage"]["completion_tokens"]

t = "帮我清理一下C盘，把临时文件都删掉"
p = g.PREFIX + g.TAIL % t

for name, mt, extra in [
    ("think_off_1400", 1400, {"chat_template_kwargs": {"enable_thinking": False}}),
    ("plain_3200", 3200, None),
]:
    out, fin, toks = raw(p, mt, extra)
    parsed = g.parse_groups(out)
    n = sum(len(v) for v in parsed.values())
    print("### %s finish=%s tokens=%s parsed=%d" % (name, fin, toks, n))
    print("   groups:", {k: len(v) for k, v in parsed.items()})
    print("   head:", repr(out[:220]))
