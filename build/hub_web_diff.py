import os, re, sqlite3, hashlib, sys, json, time
import paramiko

DB = r"C:\Users\ma139\.minimax\v2\sqlite\runtime-state.sqlite"
HOST = os.environ.get("HHOST", "107.172.86.131")
LOCAL = r"F:\workprj\MaClaw\hub\web"
REMOTE = "/data/soft/hub/web"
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

def local_map():
    out = {}
    for root, dirs, files in os.walk(LOCAL):
        for fn in files:
            full = os.path.join(root, fn)
            rel = os.path.relpath(full, LOCAL).replace("\\", "/")
            with open(full, "rb") as fh:
                out[rel] = hashlib.sha256(fh.read()).hexdigest()
    return out

PW = get_pw()
cli = paramiko.SSHClient()
cli.set_missing_host_key_policy(paramiko.AutoAddPolicy())
cli.connect(HOST, username="root", password=PW, timeout=25, banner_timeout=40, auth_timeout=40)

cmd = "cd %s && find . -type f -exec sha256sum {} + | sort -k2" % REMOTE
chan = cli.get_transport().open_session()
chan.settimeout(180)
chan.exec_command(cmd)
out = b""
while True:
    if chan.recv_ready():
        out += chan.recv(65536)
    if chan.exit_status_ready() and not chan.recv_ready():
        break
    time.sleep(0.15)
cli.close()
remote = {}
for line in out.decode("utf-8", "replace").splitlines():
    line = line.strip()
    if not line:
        continue
    parts = line.split(None, 1)
    if len(parts) != 2:
        continue
    sha, path = parts
    rel = path.lstrip("./").strip()
    remote[rel] = sha

loc = local_map()
only_local = sorted(set(loc) - set(remote))
only_remote = sorted(set(remote) - set(loc))
diff = sorted(k for k in set(loc) & set(remote) if loc[k] != remote[k])
same = len(set(loc) & set(remote)) - len(diff)
print("local files: %d  remote files: %d" % (len(loc), len(remote)))
print("identical: %d" % same)
print("DIFFERENT (%d):" % len(diff))
for k in diff:
    print("   D %s" % k)
print("ONLY IN LOCAL (%d):" % len(only_local))
for k in only_local:
    print("   A %s" % k)
print("ONLY IN REMOTE (%d):" % len(only_remote))
for k in only_remote:
    print("   R %s" % k)
