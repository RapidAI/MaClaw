import os, re, sqlite3, sys, time
import paramiko

DB = r"C:\Users\ma139\.minimax\v2\sqlite\runtime-state.sqlite"
HOST = "10.58.34.75"
USER = "mayong"
DQ = chr(34)

def get_pw():
    con = sqlite3.connect("file:" + DB + "?mode=ro", uri=True)
    cur = con.cursor()
    pat = re.compile(r"10\.58\.34\.75\s+mayong\s+([^\s,]+)")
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
    print("no node credential"); sys.exit(2)

BODY = r"""set -u
LOG=/var/lib/maclaw/srv/logs/maclaw_srv.log
echo "=== node clock (UTC) ==="; date -u
echo "=== srv log file ==="; sudo ls -l $LOG 2>&1
echo "=== bot-intake (tail 8) ==="
sudo grep -a "bot-intake" $LOG 2>/dev/null | tail -8 | cut -c1-280
echo "=== llm_round / deliver (tail 8) ==="
sudo grep -aE "llm_round|action=deliver" $LOG 2>/dev/null | tail -8 | cut -c1-280
echo "=== our bot/instance ids in srv log ==="
sudo grep -aE "bot_12dfe48f35a9ef46|bot_ccd4f1f566c6c315|inst_b3d1b6cc|inst_e3ca33b6|inst_8f61bfc0|inst_83340905" $LOG 2>/dev/null | tail -25 | cut -c1-280
echo "=== instances dirs ==="
sudo find /var/lib/maclaw/srv -maxdepth 6 -type d -name instances 2>/dev/null | while read d; do echo "--- $d"; sudo ls -la "$d" 2>/dev/null | head -12; done
echo "=== service.db strings for our bots ==="
sudo strings /var/lib/maclaw/srv/state/service.db 2>/dev/null | grep -aE "inst_b3d1b6cc|inst_e3ca33b6|bot_12dfe48f35a9ef46|bot_ccd4f1f566c6c315" | head -8
echo "=== srv log tail 20 ==="
sudo tail -20 $LOG 2>/dev/null | cut -c1-280
"""

cli = paramiko.SSHClient()
cli.set_missing_host_key_policy(paramiko.AutoAddPolicy())
cli.connect(HOST, username=USER, password=PW, timeout=25, banner_timeout=40, auth_timeout=40)
chan = cli.get_transport().open_session()
chan.settimeout(300)
chan.exec_command("bash -s")
chan.sendall(BODY.encode("utf-8"))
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
cli.close()
