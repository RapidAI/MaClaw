import os, sys, paramiko, hashlib, time

host = os.environ.get("RHOST", "10.58.34.75")
user = os.environ.get("RUSER", "mayong")
pw = os.environ.get("RPW", "")
local = os.path.join("build", "deploy_12958", "maclawsrv")
remote_dir = "/tmp/deploy_12958"
remote = remote_dir + "/maclawsrv"

with open(local, "rb") as f:
    local_sha = hashlib.sha256(f.read()).hexdigest()
print("local sha256:", local_sha)

c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect(host, username=user, password=pw, timeout=25, banner_timeout=40, auth_timeout=40)
try:
    stdin, stdout, stderr = c.exec_command("mkdir -p " + remote_dir)
    if stdout.channel.recv_exit_status() != 0:
        raise SystemExit("mkdir failed: " + stderr.read().decode("utf-8", "replace"))
    sftp = c.open_sftp()
    sftp.put(local, remote)
    sftp.close()
    print("uploaded:", remote)

    ts = time.strftime("%Y%m%d-%H%M%S")
    script = f"""set -euo pipefail
cd {remote_dir}
echo "== verify uploaded =="
sha256sum maclawsrv
if [ "$(sha256sum maclawsrv | awk '{{print $1}}')" != "{local_sha}" ]; then
  echo "upload sha mismatch"; exit 1
fi
echo "== before =="
sha256sum /opt/maclaw-node/maclawsrv
systemctl is-active maclaw-srv.service
TS={ts}
sudo -n cp -p /opt/maclaw-node/maclawsrv /opt/maclaw-node/backup/maclawsrv.bak-12958-$TS
echo "backup: /opt/maclaw-node/backup/maclawsrv.bak-12958-$TS"
sudo -n cp /tmp/deploy_12958/maclawsrv /opt/maclaw-node/maclawsrv.staging
sudo -n chmod 755 /opt/maclaw-node/maclawsrv.staging
if [ "$(sha256sum /opt/maclaw-node/maclawsrv.staging | awk '{{print $1}}')" != "{local_sha}" ]; then
  echo "staging sha mismatch"; exit 1
fi
sudo -n mv -f /opt/maclaw-node/maclawsrv.staging /opt/maclaw-node/maclawsrv
sudo -n systemctl restart maclaw-srv.service
echo "== after restart =="
sleep 5
systemctl is-active maclaw-srv.service
systemctl show maclaw-srv.service -p Id,MainPID,ActiveState --no-page
echo "== sha after =="
sha256sum /opt/maclaw-node/maclawsrv
echo "== maclawsrv version =="
curl -fsS --max-time 5 http://127.0.0.1:18080/version; echo
"""
    stdin, stdout, stderr = c.exec_command(script, timeout=90)
    out = stdout.read().decode("utf-8", "replace")
    err = stderr.read().decode("utf-8", "replace")
    code = stdout.channel.recv_exit_status()
    print(out)
    if err.strip():
        print("STDERR:", err, file=sys.stderr)
    print("REMOTE EXIT:", code)
    if code != 0:
        sys.exit(code)
finally:
    c.close()
