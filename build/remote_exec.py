import os, sys, paramiko

host = os.environ.get("RHOST", "10.58.34.75")
user = os.environ.get("RUSER", "mayong")
pw = os.environ.get("RPW", "")
timeout = int(os.environ.get("RTIMEOUT", "90"))

cmd = sys.argv[1] if len(sys.argv) > 1 else sys.stdin.read()

c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect(host, username=user, password=pw, timeout=25, banner_timeout=40, auth_timeout=40)
chan = c.get_transport().open_session()
chan.settimeout(timeout)
chan.exec_command(cmd)
out = b""
err = b""
try:
    while True:
        if chan.recv_ready():
            out += chan.recv(65536)
        if chan.recv_stderr_ready():
            err += chan.recv_stderr(65536)
        if chan.exit_status_ready() and not chan.recv_ready() and not chan.recv_stderr_ready():
            break
        import time as _t
        _t.sleep(0.15)
except Exception as e:
    out += ("\n[recv-error] " + str(e)).encode()
try:
    while chan.recv_ready():
        out += chan.recv(65536)
    while chan.recv_stderr_ready():
        err += chan.recv_stderr(65536)
except Exception:
    pass
sys.stdout.write(out.decode("utf-8", "replace"))
if err:
    sys.stdout.write("\n--- STDERR ---\n" + err.decode("utf-8", "replace"))
sys.stdout.write("\n[exit=%s]\n" % chan.recv_exit_status())
c.close()
