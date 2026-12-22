import json, urllib.request, urllib.error, os, threading, queue

d = os.path.expanduser('~/.maclaw/trajectories')
url = 'http://192.168.1.120:8080/v1/chat/completions'

def build_msgs(j):
    msgs = []
    for e in j['entries']:
        r = e['role']
        if r in ('system', 'user'):
            msgs.append({'role': r, 'content': e['content']})
        elif r == 'assistant':
            # MaClaw standard OpenAI sanitizer strips reasoning_content on wire
            m = {'role': 'assistant', 'content': e.get('content') or ''}
            if e.get('tool_calls'):
                m['tool_calls'] = e['tool_calls']
            if not m['content'] and not m.get('tool_calls'):
                m['content'] = ''
            msgs.append(m)
        elif r == 'tool_result':
            msgs.append({'role': 'tool', 'tool_call_id': e['tool_call_id'], 'content': e['content'] if isinstance(e['content'], str) else json.dumps(e['content'], ensure_ascii=False)})
    return msgs

for fname in ['2026-12-22_22-25-01.957_chat_18f3998bcc40f800.json', '2026-12-22_22-22-18.976_chat_18f39965d9d88da0.json']:
    j = json.load(open(os.path.join(d, fname), encoding='utf-8'))
    base_msgs = build_msgs(j)
    tools = j['tools']
    for variant in ['maClaw_wire', 'with_reasoning']:
        if variant == 'with_reasoning':
            msgs = []
            for e in j['entries']:
                pass
            msgs = base_msgs
            # add reasoning back
            am = [m for m in msgs if m['role'] == 'assistant']
            ai = 0
            for e in j['entries']:
                if e['role'] == 'assistant':
                    if e.get('reasoning'): am[ai]['reasoning_content'] = e['reasoning']
                    ai += 1
        else:
            msgs = base_msgs
        trials = queue.Queue()
        for _ in range(12): trials.put(1)
        q = []
        def w():
            while True:
                try: trials.get_nowait()
                except queue.Empty: return
                body = {'model':'glimmer_1_5','messages':msgs,'tools':tools,'stream':False,'max_tokens':1200}
                req = urllib.request.Request(url, data=json.dumps(body, ensure_ascii=False).encode('utf-8'), headers={'Content-Type':'application/json'})
                try:
                    with urllib.request.urlopen(req, timeout=90) as r:
                        resp = json.loads(r.read().decode('utf-8'))
                        ch = (resp.get('choices') or [{}])[0]
                        msg = ch.get('message') or {}
                        tc_names = [ (t.get('function') or {}).get('name') for t in (msg.get('tool_calls') or []) ]
                        q.append(('OK', ch.get('finish_reason'), tc_names, (msg.get('content') or '')[:80]))
                except urllib.error.HTTPError as e:
                    body_txt = e.read().decode('utf-8', 'replace')[:300]
                    q.append(('HTTP', e.code, body_txt))
                    print('  FAIL:', e.code, body_txt, flush=True)
                except Exception as e:
                    q.append(('EXC', repr(e)))
        ths = [threading.Thread(target=w) for _ in range(3)]
        for t in ths: t.start()
        for t in ths: t.join()
        fails = sum(1 for x in q if x[0] != 'OK')
        print(f"{fname[:19]} {variant}: fails={fails}/12")
        for x in q[:5]: print('   sample:', str(x)[:220])
