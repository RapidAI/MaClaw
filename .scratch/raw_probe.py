import json, urllib.request, os

base = 'http://192.168.1.120:8080'
d = os.path.expanduser('~/.maclaw/trajectories')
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

def post(path, body):
    req = urllib.request.Request(base+path, data=json.dumps(body, ensure_ascii=False).encode('utf-8'), headers={'Content-Type':'application/json'})
    return json.loads(urllib.request.urlopen(req, timeout=90).read().decode('utf-8'))

at = post('/apply-template', {'messages': msgs, 'tools': j['tools']})
prompt = at['prompt']
print('prompt tail repr:', repr(prompt[-600:]))
print('prompt len chars:', len(prompt))

open('.scratch/prompt_tail_check.txt','w',encoding='utf-8').write(prompt)
for i in range(6):
    r = post('/completion', {'prompt': prompt, 'n_predict': 800, 'temperature': 1.0, 'top_k': 64, 'top_p': 0.95, 'min_p': 0.05, 'stop': ['<|eot|>', '<|end_of_text|>'], 'cache_prompt': True, 'stream': False})
    txt = r.get('content','')
    print(f'\n===== RAW SAMPLE {i} (stop={r.get("stop_type")} n_dec={r.get("tokens_predicted")}) =====')
    print(repr(txt[:2500]))
