import os, re, sqlite3, sys, time
import paramiko

DB = r"C:\Users\ma139\.minimax\v2\sqlite\runtime-state.sqlite"
HOST = "10.58.34.75"
USER = "mayong"
DQ = chr(34)

def get_pw():
    con = sqlite3.connect("file:" + DB + "?mode=ro", uri=True)
    cur = con.cursor()
    pat = re.compile("10\\.58\\.34\\.75\\s+mayong\\s+([^\\s,]+)")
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

BODY = "set -u\necho \"=== node srv: bot-intake logs today ===\"\nsudo grep -a \"bot-intake\" /var/lib/maclaw/srv/logs/maclaw_srv.log 2>/dev/null | tail -10 | cut -c1-250\necho \"  (count today:)\"\nsudo grep -ac \"bot-intake\" /var/lib/maclaw/srv/logs/maclaw_srv.log 2>/dev/null\necho\necho \"=== node srv: llm_round / deliver ===\"\nsudo grep -aE \"llm_round|action=deliver|hub_bot_id\" /var/lib/maclaw/srv/logs/maclaw_srv.log 2>/dev/null | tail -10 | cut -c1-250\necho\necho \"=== node srv: any request log at all today ===\"\nsudo grep -a \"2026-12-14\" /var/lib/maclaw/srv/logs/maclaw_srv.log 2>/dev/null | grep -avE \"mem. stats\" | tail -12 | cut -c1-250\necho\necho \"=== node srv: instances on this node now ===\"\nsudo find /var/lib/maclaw/srv/tenants -maxdepth 4 -name 'instances' -type d 2>/dev/null | while read d; do echo \"--- $d\"; sudo ls -la \"$d\" 2>/dev/null | head -10; done\necho\necho \"=== node: can it resolve codegen? ===\"\ngetent hosts codegen.qianxin-inc.cn || echo \"no resolve\"\n"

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
