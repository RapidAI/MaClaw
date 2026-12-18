import os, re, sqlite3, hashlib, sys, time
import paramiko

DB = r"C:\Users\ma139\.minimax\v2\sqlite\runtime-state.sqlite"
BIN = r"F:\workprj\MaClaw\build\deploy\maclaw-hub"
HOST = os.environ.get("HHOST", "107.172.86.131")
VERSION = os.environ.get("HVERSION", "")
COMMIT = os.environ.get("HCOMMIT", "")
DQ = chr(34)

def fp(s):
    return hashlib.sha256(s.encode("utf-8")).hexdigest()[:16]

con = sqlite3.connect("file:" + DB + "?mode=ro", uri=True)
cur = con.cursor()
PW = None
pat = re.compile("hub\\.maclaw\\.top\\s+root\\s+([^\\s,]+)")
for (did,) in cur.execute("SELECT data_json FROM local_runtime_message_rows WHERE role='user'").fetchall():
    raw = did
    if isinstance(raw, bytes):
        raw = raw.decode("utf-8", "replace")
    m = pat.search(str(raw))
    if m:
        cand = m.group(1).strip(DQ).strip(",").strip()
        if cand:
            PW = cand
            break
if not PW:
    print("credential not found in db"); sys.exit(2)
print("credential loaded (len=%d sha=%s)" % (len(PW), fp(PW)))

if not (os.path.exists(BIN) and VERSION and COMMIT):
    print("missing binary/version/commit"); sys.exit(2)

local_sha = hashlib.sha256(open(BIN, "rb").read()).hexdigest()
with open(BIN, "rb") as fh:
    magic = fh.read(4)
print("local: size=%d sha256=%s magic=%s" % (os.path.getsize(BIN), local_sha[:16], magic.hex()))
if magic != b"\x7fELF":
    print("NOT AN ELF FILE"); sys.exit(2)

stamp = time.strftime("%Y%m%d-%H%M%S")
remote_tmp = "/tmp/maclaw-hub-%s-%s" % (VERSION, COMMIT)
cli = paramiko.SSHClient()
cli.set_missing_host_key_policy(paramiko.AutoAddPolicy())
cli.connect(HOST, username="root", password=PW, timeout=25, banner_timeout=40, auth_timeout=40)
print("connected to %s as root" % HOST)

def run(cmd, timeout=300):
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
    return out.decode("utf-8", "replace"), err.decode("utf-8", "replace"), chan.recv_exit_status()

print("uploading %s bytes to %s" % (os.path.getsize(BIN), remote_tmp))
sftp = cli.open_sftp()
sftp.put(BIN, remote_tmp)
sftp.close()
print("upload done")

script = """
set -u
BINPATH=/data/soft/hub/maclaw-hub
echo "=== staged ==="
ls -la %(tmp)s
file %(tmp)s || true
sha256sum %(tmp)s | cut -c1-64
echo
echo "=== current ==="
ls -la $BINPATH
sha256sum $BINPATH | cut -c1-64
ps -eo pid,lstart,cmd | grep -E '[m]aclaw-hub' | head -5
echo
if [ ! -f "$BINPATH" ]; then echo "FATAL: hub binary not found at $BINPATH"; exit 3; fi
NEWSTAGED=$(file -b %(tmp)s | grep -o 'ELF 64-bit' | head -1)
if [ "$NEWSTAGED" != "ELF 64-bit" ]; then echo "FATAL: staged not ELF 64-bit: $(file -b %(tmp)s)"; exit 4; fi
echo
echo "=== backup ==="
BAK="$BINPATH.bak-movefix-%(stamp)s"
cp -p "$BINPATH" "$BAK" && echo "backup: $BAK"
ls -la "$BAK"
echo
echo "=== atomic replace ==="
cp -p %(tmp)s "$BINPATH.staging" && mv -f "$BINPATH.staging" "$BINPATH" && chmod 755 "$BINPATH"
ls -la $BINPATH
sha256sum $BINPATH | cut -c1-64
echo
echo "=== restart ==="
cd /data/soft/hub && ./start.sh
sleep 12
echo "--- version probe:"
curl -fsS --max-time 6 http://127.0.0.1:9399/version || echo "VERSION PROBE FAILED"
echo
echo "--- status codes (401/404 expected):"
curl -sS -o /dev/null -w 'mobile/bootstrap %%{http_code}\n' --max-time 6 http://127.0.0.1:9399/api/mobile/bootstrap
curl -sS -o /dev/null -w 'admin/bots/servers %%{http_code}\n' --max-time 6 http://127.0.0.1:9399/api/admin/bots/servers
curl -sS -o /dev/null -w 'admin/bots/nodes %%{http_code}\n' --max-time 6 http://127.0.0.1:9399/api/admin/bots/nodes
echo "--- pid:"
ps -eo pid,lstart,cmd | grep -E '[m]aclaw-hub' | head -5
echo "=== done ==="
""" % {"tmp": remote_tmp, "stamp": stamp}
out, err, code = run(script, timeout=420)
print(out)
if err.strip():
    print("--- STDERR ---"); print(err)
print("[remote exit=%s]" % code)
cli.close()
