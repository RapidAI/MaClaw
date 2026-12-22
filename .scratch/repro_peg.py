import json, urllib.request, urllib.error, threading, queue, time

url = 'http://192.168.1.120:8080/v1/chat/completions'
tools = [
 {"type":"function","function":{"name":"tools_search","description":"Search and load tools.","parameters":{"type":"object","properties":{"query":{"type":"string"},"needs":{"type":"array","items":{"type":"string"}}}}}},
 {"type":"function","function":{"name":"web_search","description":"Search public web information.","parameters":{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}}},
 {"type":"function","function":{"name":"bash","description":"Run one local command.","parameters":{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}}},
 {"type":"function","function":{"name":"write_file","description":"Write a file.","parameters":{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}}},
 {"type":"function","function":{"name":"current_datetime","description":"Read current date/time.","parameters":{"type":"object","properties":{},"required":[]}}},
]
sys_prompt = "You are MaClaw, AI personal assistant. Respond in Simplified Chinese. First thing user sees: short one-sentence update before calling a tool. Use tools when needed; otherwise answer directly in plain text without role prefixes."

tasks = queue.Queue()
prompts = [
    [{"role":"system","content":sys_prompt},{"role":"user","content":"上海天气"}],
    [{"role":"system","content":sys_prompt},{"role":"user","content":"北京天气，生成pdf"}],
    [{"role":"system","content":sys_prompt},{"role":"user","content":"打个结"}],
    [{"role":"system","content":sys_prompt},{"role":"user","content":"你好"}],
    [{"role":"system","content":sys_prompt},{"role":"user","content":"继续"}],
    [{"role":"system","content":sys_prompt},{"role":"user","content":"重庆天气"}],
]
for i in range(36):
    tasks.put(i % len(prompts))

fails = []
lock = threading.Lock()
done = [0]

def worker():
    while True:
        try:
            idx = tasks.get_nowait()
        except queue.Empty:
            return
        body = {"model":"glimmer_1_5","messages":prompts[idx],"tools":tools,"stream":True,"max_tokens":900}
        req = urllib.request.Request(url, data=json.dumps(body, ensure_ascii=False).encode('utf-8'), headers={'Content-Type':'application/json'})
        rc, content, tool_names, finish = "", "", [], ""
        err = None
        try:
            with urllib.request.urlopen(req, timeout=120) as r:
                for raw in r:
                    line = raw.decode('utf-8', 'replace').strip()
                    if not line.startswith('data:'): continue
                    payload = line[5:].strip()
                    if payload == '[DONE]': break
                    try: d = json.loads(payload)
                    except Exception: continue
                    if 'error' in d:
                        err = d['error'].get('message', str(d['error']))
                        break
                    for c in d.get('choices', []):
                        delta = c.get('delta') or {}
                        rc += delta.get('reasoning_content') or ''
                        content += delta.get('content') or ''
                        for tc in (delta.get('tool_calls') or []):
                            fn = (tc.get('function') or {}).get('name')
                            if fn: tool_names.append(fn)
                        if c.get('finish_reason'): finish = c['finish_reason']
        except Exception as e:
            err = 'EXC ' + repr(e)
        with lock:
            done[0] += 1
            if err:
                fails.append({'prompt': prompts[idx][-1]['content'], 'err': err, 'reasoning_tail': rc[-400:], 'content_tail': content[-400:], 'tools': tool_names, 'finish': finish})
                print(f"[FAIL {len(fails)}] prompt={prompts[idx][-1]['content']!r} err={err} rc_tail={rc[-150:]!r} content_tail={content[-150:]!r} tools={tool_names} finish={finish}", flush=True)
            else:
                print(f"[ok] done={done[0]} finish={finish} tools={tool_names} content_len={len(content)}", flush=True)
        tasks.task_done()

ths = [threading.Thread(target=worker) for _ in range(4)]
for t in ths: t.start()
for t in ths: t.join()
print('TOTAL fails:', len(fails), '/ 36')
json.dump(fails, open('.scratch/peg_fails.json','w'), ensure_ascii=False, indent=2)
