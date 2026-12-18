import os, re, sqlite3, hashlib, sys, time
import paramiko

DB = r"C:\Users\ma139\.minimax\v2\sqlite\runtime-state.sqlite"
HOST = os.environ.get("HHOST", "107.172.86.131")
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
if not PW:
    print("no credential"); sys.exit(2)

script_path = sys.argv[1]
with open(script_path, "r", encoding="utf-8") as fh:
    body = fh.read()

cli = paramiko.SSHClient()
cli.set_missing_host_key_policy(paramiko.AutoAddPolicy())
cli.connect(HOST, username="root", password=PW, timeout=25, banner_timeout=40, auth_timeout=40)
chan = cli.get_transport().open_session()
chan.settimeout(300)
chan.exec_command("bash -s")
chan.sendall(body.encode("utf-8"))
chan.shutdown_write()
out, err = b"", b""
while True:
    if chan.recv_ready():
        out += chan.recv(65536)
    if chan.recv_stderr_ready():
        err += chan.recv_stderr(65536)
    if chan.exit_status_ready() and not chan.recv_ready() and not chan.recv_stderr_ready():
        break
    time.sleep(0.15)
print(out.decode("utf-8", "replace"))
if err.strip():
    print("--- STDERR ---")
    print(err.decode("utf-8", "replace"))
print("[exit=%s]" % chan.recv_exit_status())
cli.close()
