#!/bin/bash
echo "=== unit maclaw-botnode ==="
systemctl cat maclaw-botnode 2>/dev/null | sed -n "1,60p"
echo "=== botnode.env keys ==="
cut -d= -f1 /etc/maclaw/botnode.env 2>/dev/null
echo "=== botnode process env keys (srv/admin related) ==="
pid=$(systemctl show -p MainPID --value maclaw-botnode 2>/dev/null)
echo "pid=$pid"
if [ -n "$pid" ] && [ "$pid" != "0" ]; then tr "\0" "\n" < /proc/$pid/environ 2>/dev/null | cut -d= -f1 | grep -Ei "MACLAW_ADMIN_SECRET|BOTNODE_SRV|EDGELINK|SRV_ADMIN" ; fi
echo "=== botnode binary version ==="
/opt/maclaw-node/botnode --version 2>&1 | head -3
echo "=== node state ==="
cat /var/lib/maclaw/botnode.json 2>/dev/null | head -c 400
echo ""