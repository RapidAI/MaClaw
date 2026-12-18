set -u
echo "=== node srv addr (from botnode.env) ==="
grep -E '^BOTNODE_SRV_ADDR=' /etc/maclaw/botnode.env 2>/dev/null
echo
SRV=$(grep -E '^BOTNODE_SRV_ADDR=' /etc/maclaw/botnode.env 2>/dev/null | cut -d= -f2- | tr -d '"')
SECRET=$(grep -E '^MACLAW_ADMIN_SECRET=' /etc/maclaw/maclawsrv.env 2>/dev/null | cut -d= -f2- | tr -d '"')
echo "srv addr = $SRV  (secret len = ${#SECRET})"
echo
echo "=== instances on the node srv ==="
if [ -n "$SRV" ]; then
  curl -s -m 15 -H "X-MaClaw-Admin-Secret: $SECRET" "$SRV/api/v1/instances" | head -c 4000
  echo
fi
echo
echo "=== srv log: bot-intake lines (last 20) ==="
L=/var/lib/maclaw/srv/logs/maclaw_srv.log
grep -n "bot-intake" "$L" 2>/dev/null | tail -20
echo
echo "=== srv log: lines for bot 2fab545e2bf15074 ==="
grep -n "2fab545e2bf15074" "$L" 2>/dev/null | tail -20
echo
echo "=== srv log: upstream / llm / decision failures (last 30) ==="
grep -niE "upstream|LLM_UPSTREAM|hub_to_upstream|undecided|decision|codegen" "$L" 2>/dev/null | tail -30
echo
echo "=== srv log tail 40 ==="
tail -40 "$L" 2>/dev/null
