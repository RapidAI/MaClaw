echo '=== botnode.json ==='
cat /var/lib/maclaw/botnode.json 2>&1
echo
echo '=== botnode.env ==='
sed -E 's/(TOKEN|CODE|KEY|SECRET)=.*/\1=<redacted>/' /etc/maclaw/botnode.env 2>&1
echo '=== botnode connections ==='
ss -tnp 2>/dev/null | grep -i botnode | head -10
echo '=== all established to 443 ==='
ss -tnp state established 2>/dev/null | head -15
echo '=== botnode service detail ==='
systemctl show maclaw-botnode -p ActiveState -p SubState -p ExecMainStartTimestamp -p NRestarts 2>&1
