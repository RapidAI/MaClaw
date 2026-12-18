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

BODY = "set -u\nF=/var/lib/maclaw/srv/tenants/tenant_b50e4314-2315-4c2c-82db-5b7744ea98f0/users/user_e2c35410-4b05-47ee-8229-77224042e7d1/config/app_config.json\necho \"=== llm / provider section of user_e2c35410 ===\"\nsudo cat \"$F\" 2>/dev/null | tr ',' '\\n' | grep -iE 'codegen|qianxin|deepseek|base_url|provider|model|api_key' | head -40\necho\necho \"=== srv log: last bot activity ===\"\nsudo tail -30 /var/lib/maclaw/srv/logs/maclaw_srv.log 2>/dev/null | cut -c1-220\n"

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
