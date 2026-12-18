TOK=$(grep -E '^MACLAW_ADMIN_SECRET=' /etc/maclaw/maclawsrv.env | cut -d= -f2-)
timeout 25 curl -s -m 20 -H "Authorization: Bearer $TOK" "http://127.0.0.1:18080/api/v1/admin/export?include_secrets=true&confirm=true&include_messages=false&include_runs=false&include_audit=false" -o /tmp/exp2.json
echo "bytes=$(wc -c < /tmp/exp2.json)"
/usr/bin/python3 - <<'PY'
import json
d = json.load(open("/tmp/exp2.json"))
def find(o, path=""):
    if isinstance(o, dict):
        for k, v in o.items():
            if k in ("app_config",):
                yield from find(v, path + "/" + k)
            elif isinstance(v, (dict, list)):
                yield from find(v, path + "/" + str(k))
            else:
                yield path + "/" + k, v
    elif isinstance(o, list):
        for i, v in enumerate(o):
            yield from find(v, path + "[%d]" % i)

hits = {p: v for p, v in find(d) if any(s in p.lower() for s in ("llm", "provider", "role", "model"))}
for p, v in sorted(hits.items()):
    s = str(v)
    if len(s) > 220:
        s = s[:220] + "..."
    if any(k in p.lower() for k in ("key", "secret", "token")):
        s = "<redacted len=%d>" % len(s)
    print(p, "=", s)
PY
