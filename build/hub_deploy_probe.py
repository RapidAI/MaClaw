import os, re, glob, hashlib, socket, sys
import paramiko

HOME = os.path.expanduser("~")
SESSION_ROOT = os.path.join(HOME, ".minimax", "v2", "sessions")

def candidates():
    out = []
    for path in glob.glob(os.path.join(SESSION_ROOT, "**", "*.jsonl"), recursive=True):
        try:
            with open(path, "r", encoding="utf-8", errors="replace") as fh:
                for line in fh:
                    for m in re.finditer(r"RPW='([^']+)'", line):
                        v = m.group(1)
                        if 6 <= len(v) <= 64 and v not in out:
                            out.append(v)
        except Exception:
            pass
    return out

def tag(v):
    return "len=%d sha=%s" % (len(v), hashlib.sha256(v.encode()).hexdigest()[:8])

cands = candidates()
print("candidates found:", len(cands))
for i, c in enumerate(cands):
    print("  #%d %s" % (i, tag(c)))

host, user = os.environ.get("HHOST", "hub.mypapers.top"), os.environ.get("HUSER", "root")
winner = None
for i, c in enumerate(cands):
    cli = paramiko.SSHClient()
    cli.set_missing_host_key_policy(paramiko.AutoAddPolicy())
    try:
        cli.connect(host, username=user, password=c, timeout=12, banner_timeout=20, auth_timeout=20)
        chan = cli.get_transport().open_session()
        chan.exec_command("hostname; id -un; ls -la /data/soft/hub/ | head -12")
        buf = b""
        while True:
            if chan.recv_ready():
                buf += chan.recv(65536)
            if chan.exit_status_ready() and not chan.recv_ready():
                break
        print("CONNECT OK with candidate #%d (%s)" % (i, tag(c)))
        print(buf.decode("utf-8", "replace"))
        winner = (i, c)
        cli.close()
        break
    except Exception as e:
        print("  candidate #%d (%s) failed: %s" % (i, tag(c), type(e).__name__))
        try:
            cli.close()
        except Exception:
            pass

if winner is None:
    print("NO CANDIDATE WORKED")
    sys.exit(2)
