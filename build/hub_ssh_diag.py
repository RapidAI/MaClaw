import os, re, sqlite3, hashlib, socket, sys, json
import paramiko

DB = r"C:\Users\ma139\.minimax\v2\sqlite\runtime-state.sqlite"
con = sqlite3.connect("file:" + DB + "?mode=ro", uri=True)
cur = con.cursor()

DQ = chr(34)

def fp(s):
    return hashlib.sha256(s.encode("utf-8")).hexdigest()[:16]

PW = None
pat = re.compile("hub\\.maclaw\\.top\\s+root\\s+([^\\s,]+)")
for (did,) in cur.execute("SELECT data_json FROM local_runtime_message_rows WHERE role='user'").fetchall():
    raw = did
    if isinstance(raw, bytes):
        raw = raw.decode("utf-8", "replace")
    s = str(raw)
    m = pat.search(s)
    if m:
        cand = m.group(1).strip(DQ).strip(",").strip()
        if cand and not cand.endswith(","):
            PW = cand
            break
if not PW:
    print("credential not found in db"); sys.exit(2)
print("credential loaded from db: len=%d sha=%s" % (len(PW), fp(PW)))

print("paramiko version:", paramiko.__version__)

for host in ("hub.maclaw.top", "107.172.86.131"):
    try:
        infos = socket.getaddrinfo(host, 22, proto=socket.IPPROTO_TCP)
        addrs = sorted(set(i[4][0] for i in infos))
    except Exception as e:
        addrs = ["DNS_ERR:" + str(e)]
    print("%s -> %s" % (host, addrs))
    try:
        s = socket.create_connection((host, 22), timeout=8)
        s.close()
        print("   tcp/22 open")
    except Exception as e:
        print("   tcp/22 ERR %s: %s" % (type(e).__name__, e))

for host in ("hub.maclaw.top", "107.172.86.131"):
    try:
        t = paramiko.Transport((host, 22))
        t.start_client(timeout=20)
        print("%s kex ok, serverkey=%s" % (host, t.get_remote_server_key().get_fingerprint().hex()))
        try:
            t.auth_none("root")
            print("   auth_none SUCCEEDED (no password needed)")
        except paramiko.BadAuthenticationType as e:
            print("   allowed auth types for root:", e.allowed_types)
        except Exception as e:
            print("   auth_none:", type(e).__name__, e)
        t.close()
    except Exception as e:
        print("%s transport ERR %s: %s" % (host, type(e).__name__, e))

for user in ("root", "mayong"):
    try:
        cli = paramiko.SSHClient()
        cli.set_missing_host_key_policy(paramiko.AutoAddPolicy())
        cli.connect("107.172.86.131", username=user, password=PW, timeout=20,
                    banner_timeout=30, auth_timeout=30, allow_agent=False, look_for_keys=False)
        print("PASSWORD AUTH OK: %s@107.172.86.131" % user)
        cli.close()
        break
    except paramiko.AuthenticationException as e:
        print("PASSWORD AUTH FAIL: %s@107.172.86.131 (%s)" % (user, e))
    except Exception as e:
        print("PASSWORD AUTH ERR: %s@107.172.86.131 %s: %s" % (user, type(e).__name__, e))
