echo '=== resolve hub.maclaw.top from node ==='
getent hosts hub.maclaw.top
echo '=== nginx conf grep hub ==='
grep -rn 'hub.maclaw.top' /etc/nginx/ 2>/dev/null | head -10
echo '=== nginx upstreams ==='
grep -rn 'proxy_pass' /etc/nginx/conf.d/ /etc/nginx/nginx.conf 2>/dev/null | head -20
echo '=== hub binary on node? ==='
ls -la /opt/maclaw-hub 2>&1 | head -10
ps aux | grep -i 'maclaw-hub|hubcenter|/hub' | grep -v grep | head -10
