echo '=== grep requestId on node ==='
grep -rl 'mxmzbeg2' /var/lib/maclaw /opt/maclaw-node /tmp /var/log 2>/dev/null | head -20
echo '=== grep in containers ==='
for c in maclaw-work-8dd765c4707f484e maclaw-desktop-8dd765c4707f484e; do
  echo "-- $c --"
  docker exec $c bash -lc "grep -rl 'mxmzbeg2' /root /home /tmp /var/log /var/lib 2>/dev/null | head -10" 2>&1 | head -12
done
echo '=== work container processes ==='
docker exec maclaw-work-8dd765c4707f484e bash -lc 'ps aux | head -30' 2>&1 | head -35
echo '=== work container maclaw dirs ==='
docker exec maclaw-work-8dd765c4707f484e bash -lc 'ls -la /root 2>/dev/null | head -25; echo ---; ls -la /home 2>/dev/null | head -10; echo ---; ls -la /data 2>/dev/null | head -10' 2>&1 | head -50
