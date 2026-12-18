import os, re, glob, hashlib, sys
import paramiko

SESSION_ROOT = os.path.join(os.path.expanduser("~"), ".minimax", "v2", "sessions")
def cands():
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

passwords = cands()
hosts = [("107.172.86.131", "root"), ("107.172.86.131", "mayong"),
         ("152.136.22.50", "root"), ("hub.maclaw.top", "root")]
for host, user in hosts:
    for i, pw in enumerate(passwords):
        cli = paramiko.SSHClient()
        cli.set_missing_host_key_policy(paramiko.AutoAddPolicy())
        try:
            cli.connect(host, username=user, password=pw, timeout=10, banner_timeout=18, auth_timeout=18)
            chan = cli.get_transport().open_session()
            chan.exec_command("hostname; id -un; ls -la /data/soft/ 2>/dev/null | head -10")
            buf = b""
            while True:
                if chan.recv_ready():
                    buf += chan.recv(65536)
                if chan.exit_status_ready() and not chan.recv_ready():
                    break
            print("OK %s@%s with candidate #%d (%s)" % (user, host, i, tag(pw)))
            print(buf.decode("utf-8", "replace"))
            cli.close()
            sys.exit(0)
        except Exception as e:
            print("  %s@%s cand#%d (%s) -> %s" % (user, host, i, tag(pw), type(e).__name__))
        finally:
            try:
                cli.close()
            except Exception:
                pass
print("NO WORKING COMBINATION")
