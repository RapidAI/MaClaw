import os, sys, paramiko
host = os.environ.get("RHOST", "10.58.34.75")
user = os.environ.get("RUSER", "mayong")
pw = os.environ.get("RPW", "")
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect(host, username=user, password=pw, timeout=25, banner_timeout=40, auth_timeout=40)
sftp = c.open_sftp()
try:
    sftp.mkdir("/tmp/deploy_12957")
except Exception:
    pass
for name in ("maclawsrv", "desktopd"):
    local = os.path.join("build", "deploy_12957", name)
    remote = "/tmp/deploy_12957/" + name
    sftp.put(local, remote)
    print("uploaded", name, os.path.getsize(local))
sftp.close()
c.close()
