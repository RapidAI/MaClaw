#!/bin/bash
getval() { grep -E "^$1=" "$2" 2>/dev/null | head -1 | cut -d= -f2- | tr -d "\r"; }
SRV=$(getval MACLAW_ADMIN_SECRET /etc/maclaw/maclawsrv.env)
NODE=$(getval BOTNODE_SRV_ADMIN /etc/maclaw/botnode.env)
echo "srv_secret_len=${#SRV} node_reported_len=${#NODE}"
if [ -z "$SRV" ] || [ -z "$NODE" ]; then echo "one side empty"; exit 0; fi
A=$(printf %s "$SRV" | sha256sum | cut -c1-16)
B=$(printf %s "$NODE" | sha256sum | cut -c1-16)
echo "srv_hash=$A node_hash=$B"
if [ "$A" = "$B" ]; then echo "MATCH: the secret the node reported is the one its srv uses"; else echo "DIFFERENT"; fi
echo "=== srv admin secret set in srv env? ==="
grep -c "^MACLAW_ADMIN_SECRET=" /etc/maclaw/maclawsrv.env
echo "=== node srv addr + port alive ==="
grep "^BOTNODE_SRV_ADDR=" /etc/maclaw/botnode.env | sed "s/=.*/= <set>/"