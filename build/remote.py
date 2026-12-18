import os, sys, paramiko

host = os.environ.get("RHOST", "10.58.34.75")
user = os.environ.get("RUSER", "mayong")
pw = os.environ.get("RPW", "")
mode = sys.argv[1]

c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect(host, username=user, password=pw, timeout=25, banner_timeout=40, auth_timeout=40)

if mode == "get":
    src, dst = sys.argv[2], sys.argv[3]
    sftp = c.open_sftp()
    sftp.get(src, dst)
    st = os.stat(dst)
    sftp.close()
    print("downloaded %s -> %s (%d bytes)" % (src, dst, st.st_size))
else:
    if mode == "rootfile":
        cmd = open(sys.argv[2], "r", encoding="utf-8").read()
    else:
        cmd = sys.argv[2]
    chan = c.get_transport().open_session()
    chan.settimeout(int(os.environ.get("RTIMEOUT", "180")))
    if mode in ("root", "rootfile"):
        chan.exec_command("sudo -S -p '' bash -s")
        chan.sendall(cmd.encode() + b"\n")
        chan.shutdown_write()
    else:
        chan.exec_command(cmd)
    out, err = b"", b""
    import time as _t
    while True:
        if chan.recv_ready():
            out += chan.recv(65536)
        if chan.recv_stderr_ready():
            err += chan.recv_stderr(65536)
        if chan.exit_status_ready() and not chan.recv_ready() and not chan.recv_stderr_ready():
            break
        _t.sleep(0.15)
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
