# -*- coding: utf-8 -*-
import json, sys
sys.path.insert(0, "/home/znsoft/id_data")
import gen_synth5 as g
out = g.chat(g.PREFIX + g.TAIL % "帮我清理一下C盘，把临时文件都删掉", max_tokens=1400)
print("=== RAW (tail) ===")
print(out[-1800:])
print("=== PARSED ===")
print(json.dumps(g.parse_groups(out), ensure_ascii=False, indent=1)[:2500])
