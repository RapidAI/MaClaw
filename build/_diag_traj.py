import json, glob, os
for p in sorted(glob.glob(r'C:\Users\ma139\.maclaw\trajectories\2026-12-18_*')):
    d = json.load(open(p, encoding='utf-8'))
    print(os.path.basename(p)[11:35], d.get('kind'), d.get('status'), 'iters', d.get('iterations'), 'tools', d.get('tool_call_count'), 'in', d.get('input_tokens'), 'out', d.get('output_tokens'), 'err', str(d.get('error'))[:60], 'start', d.get('start_time'), 'end', d.get('end_time'))
