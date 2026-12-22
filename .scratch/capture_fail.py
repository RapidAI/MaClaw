import json, urllib.request, urllib.error, os, threading, queue

d = os.path.expanduser('~/.maclaw/trajectories')
url = 'http://192.168.1.120:8080/v1/chat/completions'
j = json.load(open(os.path.join(d, '2026-12-22_22-22-18.976_chat_18f39965d9d88da0.json'), encoding='utf-8'))

msgs = []
for e in j['entries']:
    r = e['role']
    if r in ('system', 'user'):
        msgs.append({'role': r, 'content': e['content']})
    elif r == 'assistant':
        m = {'role': 'assistant', 'content': e.get('content') or ''}
        if e.get('tool_calls'): m['tool_calls'] = e['tool_calls']
        msgs.append(m)
    elif r == 'tool_result':
        msgs.append({'role': 'tool', 'tool_call_id': e['tool_call_id'], 'content': e['content'] if isinstance(e['content'], str) else json.dumps(e['content'], ensure_ascii=False)})

body = {'model':'glimmer_1_5','messages':msgs,'tools':j['tools'],'stream':True,'max_tokens':1200}

found = []
lock = threading.Lock()

def one(i):
    req = urllib.request.Request(url, data=json.dumps(body, ensure_ascii=False).encode('utf-8'), headers={'Content-Type':'application/json'})
    rc, ct, tcs, timings = [], [], {}, {}
    err = None
    try:
        with urllib.request.urlopen(req, timeout=90) as r:
            for raw in r:
                line = raw.decode('utf-8', 'replace').strip()
                if not line.startswith('data:'): continue
                p = line[5:].strip()
                if p == '[DONE]': break
                try: d = json.loads(p)
                except Exception: continue
                if 'error' in d:
                    err = d['error']
                    break
                for c in d.get('choices', []):
                    delta = c.get('delta') or {}
                    if delta.get('reasoning_content'): rc.append(delta['reasoning_content'])
                    if delta.get('content'): ct.append(delta['content'])
                    for t in (delta.get('tool_calls') or []):
                        idx = t.get('index', 0)
                        cur = tcs.setdefault(idx, {'name':'','args':''})
                        fn = t.get('function') or {}
                        cur['name'] += fn.get('name') or ''
                        cur['args'] += fn.get('arguments') or ''
    except Exception as e:
        err = repr(e)
    if err:
        with lock:
            found.append({'err': err, 'reasoning': ''.join(rc), 'content': ''.join(ct), 'tool_calls': list(tcs.values())})
            print(f"=== FAILURE captured ({len(found)}) ===")
            print('err:', err)
            print('reasoning:', ''.join(rc)[-1500:])
            print('content:', ''.join(ct))
            print('tool_calls:', json.dumps(list(tcs.values()), ensure_ascii=False))
            print('raw-ish reconstructed content+tc end:', ((''.join(ct))[-500:]))

ths = [threading.Thread(target=one, args=(i,)) for i in range(12)]
for t in ths: t.start()
for t in ths: t.join()
json.dump(found, open('.scratch/captured_fails.json','w'), ensure_ascii=False, indent=2)
