import os, re, sqlite3, hashlib, sys, json, time
import paramiko

DB = r"C:\Users\ma139\.minimax\v2\sqlite\runtime-state.sqlite"
HOST = os.environ.get("HHOST", "107.172.86.131")
LOCAL = r"F:\workprj\MaClaw\hub\web"
REMOTE = "/data/soft/hub/web"
DQ = chr(34)

FILES = [
    "admin/bot-tab.js",
    "admin/bot-tab.test.js",
    "admin/desktop-tab.js",
    "admin/desktop-tab.test.js",
    "mbot/index.html",
    "mbot/mbot-app.js",
    "mbot/mbot-logic.js",
    "mbot/mbot.css",
]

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

def sha_file(p):
    with open(p, "rb") as fh:
        return hashlib.sha256(fh.read()).hexdigest()

PW = get_pw()
cli = paramiko.SSHClient()
cli.set_missing_host_key_policy(paramiko.AutoAddPolicy())
cli.connect(HOST, username="root", password=PW, timeout=25, banner_timeout=40, auth_timeout=40)

stamp = time.strftime("%Y%m%d-%H%M%S")
sftp = cli.open_sftp()

print("=== backup + upload ===")
for rel in FILES:
    rp = REMOTE + "/" + rel
    lp = os.path.join(LOCAL, rel.replace("/", os.sep))
    if not os.path.exists(lp):
        print("SKIP (missing local):", rel); continue
    bak = rp + ".bak-movefix-" + stamp
    try:
        sftp.stat(rp)
        sftp.rename(rp, bak)
        print("backup:", bak)
    except IOError:
        print("no remote file (fresh):", rel)
    tmp = rp + ".staging"
    sftp.put(lp, tmp)
    sftp.rename(tmp, rp)
    print("uploaded:", rel, "sha256=%s" % sha_file(lp)[:16])

def run(cmd, timeout=180):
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
    return out.decode("utf-8", "replace"), err.decode("utf-8", "replace")

print()
print("=== verify remote sha256 ===")
cmd = "cd %s && sha256sum %s" % (REMOTE, " ".join(FILES))
out, err = run(cmd)
print(out)
if err.strip():
    print("STDERR:", err)
print("=== expected ===")
for rel in FILES:
    lp = os.path.join(LOCAL, rel.replace("/", os.sep))
    if os.path.exists(lp):
        print("%s  %s" % (sha_file(lp), rel))
sftp.close()
cli.close()
