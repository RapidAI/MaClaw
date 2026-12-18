F=$(ls /var/lib/maclaw/srv/tenants/*/users/*/config/app_config.json 2>/dev/null | head -1)
echo "file=$F"
cp "$F" /tmp/appcfg.json 2>/dev/null
echo "bytes=$(wc -c < /tmp/appcfg.json)"
