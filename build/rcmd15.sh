cd /opt/maclaw-src
echo '===== BotIntakeBudget / late pass budget ====='
grep -rn "BotIntakeBudget\s*=\|lateIntakeDecision(" corelib/agentservice/*.go | grep -v _test | head -10
awk '/func lateIntakeDecision/,/^}/' corelib/agentservice/bot_intake.go | head -40
echo '===== srv admin export (secrets redacted) ====='
TOK=$(grep -E 'SRV_ADMIN|ADMIN_TOKEN' /etc/maclaw/maclawsrv.env 2>/dev/null | head -1 | cut -d= -f2)
[ -z "$TOK" ] && TOK=$(grep -E 'BOTNODE_SRV_ADMIN' /etc/maclaw/botnode.env | cut -d= -f2)
echo "token_len=${#TOK}"
timeout 20 curl -s -m 15 -H "Authorization: Bearer $TOK" "http://127.0.0.1:18080/api/v1/admin/export?include_secrets=true&confirm=true" -o /tmp/export.json
echo "export_bytes=$(wc -c < /tmp/export.json)"
python3 - <<'PY'
import json
try:
    d = json.load(open("/tmp/export.json"))
except Exception as e:
    print("parse err", e); raise SystemExit
def scrub(o, depth=0):
    if isinstance(o, dict):
        out = {}
        for k, v in o.items():
            lk = k.lower()
            if any(s in lk for s in ("key", "secret", "token", "password")) and isinstance(v, str) and v:
                out[k] = "<present len=%d>" % len(v)
            else:
                out[k] = scrub(v, depth+1)
        return out
    if isinstance(o, list):
        return [scrub(x, depth+1) for x in o]
    return o
print(json.dumps(scrub(d), ensure_ascii=False, indent=2)[:3000])
PY
