import os, re, sqlite3, hashlib, sys, json, time, difflib
import paramiko

DB = r"C:\Users\ma139\.minimax\v2\sqlite\runtime-state.sqlite"
HOST = os.environ.get("HHOST", "107.172.86.131")
LOCAL = r"F:\workprj\MaClaw\hub\web"
DQ = chr(34)

def get_pw():
    con = sqlite3.connect("file:" + DB + "?mode=ro", uri=True)
    cur = con.cursor()
    pat = re.compile("hub\\.maclaw\\.top\\s+root\\s+([^\\s,]+)")
    for (did,) in cur.execute("SELECT data_json FROM local_runtime_message_rows WHERE role='user'").fetchall():
        raw = did
        if isinstance(raw, bytes):
            raw = raw.decode("utf-8", "replace")
        m = pat.search(str(raw))
        if m:
            c = m.group(1).strip(DQ).strip(",").strip()
            if c:
                return c
    return None

PW = get_pw()
cli = paramiko.SSHClient()
cli.set_missing_host_key_policy(paramiko.AutoAddPolicy())
cli.connect(HOST, username="root", password=PW, timeout=25, banner_timeout=40, auth_timeout=40)

def run(cmd, timeout=120):
    chan = cli.get_transport().open_session()
    chan.settimeout(timeout)
    chan.exec_command(cmd)
    out, err = b"", b""
    while True:
        if chan.recv_ready():
            out += chan.recv(65536)
        if chan.recv_stderr_ready():
            err += chan.recv_stderr(65536)
        if chan.exit_status_ready() and not chan.recv_ready() and not chan.recv_stderr_ready():
            break
        time.sleep(0.15)
    return out.decode("utf-8", "replace")

sftp = cli.open_sftp()
for rel in ("mbot/mbot-logic.js", "mbot/mbot-app.js", "mbot/index.html", "mbot/mbot.css"):
    rp = "/data/soft/hub/web/" + rel
    lp = os.path.join(LOCAL, rel.replace("/", os.sep))
    with sftp.open(rp, "rb") as fh:
        remote_txt = fh.read().decode("utf-8", "replace")
    with open(lp, "rb") as fh:
        local_txt = fh.read().decode("utf-8", "replace")
    if rel.endswith(".css"):
        rlines, llines = remote_txt.splitlines(), local_txt.splitlines()
    else:
        rlines = remote_txt.splitlines()
        llines = local_txt.splitlines()
    dl = list(difflib.unified_diff(rlines, llines, fromfile="remote/" + rel, tofile="local/" + rel, lineterm="", n=1))
    print("=== %s  remote_lines=%d local_lines=%d  diff_lines=%d" % (rel, len(rlines), len(llines), len(dl)))
    for line in dl[:60]:
        print("   " + line[:200])
    print()
sftp.close()
cli.close()
