set -euo pipefail
cd /tmp/deploy_12957
echo "== verify uploaded =="
sha256sum maclawsrv desktopd
file maclawsrv desktopd
echo "== before =="
sha256sum /opt/maclaw-node/maclawsrv /opt/maclaw-node/desktopd
docker ps -a --filter name=maclaw-desktop- --format '{{.ID}} {{.Status}} {{.Names}}'
TS=$(date +%Y%m%d-%H%M%S)
cp -p /opt/maclaw-node/maclawsrv /opt/maclaw-node/backup/maclawsrv.bak-12957-$TS
cp -p /opt/maclaw-node/desktopd /opt/maclaw-node/backup/desktopd.bak-12957-$TS
echo "backup: maclawsrv.bak-12957-$TS desktopd.bak-12957-$TS"
cp /tmp/deploy_12957/maclawsrv /opt/maclaw-node/maclawsrv.staging
chmod 755 /opt/maclaw-node/maclawsrv.staging
mv -f /opt/maclaw-node/maclawsrv.staging /opt/maclaw-node/maclawsrv
cp /tmp/deploy_12957/desktopd /opt/maclaw-node/desktopd.staging
chmod 755 /opt/maclaw-node/desktopd.staging
mv -f /opt/maclaw-node/desktopd.staging /opt/maclaw-node/desktopd
systemctl restart maclaw-srv.service
systemctl restart maclaw-desktopd.service
echo "== after restart =="
sleep 5
systemctl is-active maclaw-srv.service maclaw-desktopd.service
systemctl show maclaw-srv.service maclaw-desktopd.service -p Id,MainPID,ActiveState --no-page
echo "== sha after =="
sha256sum /opt/maclaw-node/maclawsrv /opt/maclaw-node/desktopd
echo "== maclawsrv version =="
curl -fsS --max-time 5 http://127.0.0.1:18080/version; echo
echo "== desktopd health =="
tok=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env | tail -n 1 | tr -d '"' | tr -d "'" | tr -d '[:space:]')
curl -fsS --max-time 5 -H "Authorization: Bearer $tok" http://127.0.0.1:18081/v1/health; echo
echo "== containers after =="
docker ps -a --filter name=maclaw-desktop- --format '{{.ID}} {{.Status}} {{.Names}}'
