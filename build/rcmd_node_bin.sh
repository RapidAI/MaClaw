set -u
echo "=== /opt/maclaw-node ==="
ls -la /opt/maclaw-node/
echo
for b in maclawsrv desktopd botnode; do
  echo "--- $b --version"
  /opt/maclaw-node/$b --version 2>&1 | head -6
done
echo
echo "=== srv instances (using the node's own srv secret) ==="
SRV=127.0.0.1:18080
SECRET=$(grep -E '^BOTNODE_SRV_ADMIN=' /etc/maclaw/botnode.env 2>/dev/null | cut -d= -f2- | tr -d '"')
echo "secret len = ${#SECRET}"
curl -s -m 15 -H "X-MaClaw-Admin-Secret: $SECRET" "http://$SRV/api/v1/instances" | head -c 2500
echo
echo "=== srv users/tenants ==="
ls -la /var/lib/maclaw/srv/tenants/ 2>/dev/null | head -20
