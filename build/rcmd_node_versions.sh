set -u
echo "=== binaries and versions ==="
for b in maclawsrv desktopd botnode; do
  for d in /usr/local/bin /opt/maclaw/bin /usr/bin; do
    if [ -x "$d/$b" ]; then
      echo "--- $d/$b"
      ls -la "$d/$b"
      "$d/$b" --version 2>&1 | head -5
    fi
  done
done
echo
echo "=== units ==="
systemctl list-units --type=service --all 2>/dev/null | grep -iE "maclaw|desktopd|botnode" | head -20
echo
echo "=== unit files ==="
for u in maclaw-srv maclawsrv maclaw-desktopd maclaw-botnode; do
  systemctl cat "$u" 2>/dev/null | head -20
done
echo
echo "=== srv env keys (masked) ==="
sed -E 's/=.*/=<masked>/' /etc/maclaw/maclawsrv.env 2>/dev/null
echo
echo "=== build_number in repo? (node has none) ==="
echo
echo "=== edge link: is the node connected to the hub ==="
systemctl status maclaw-botnode --no-pager 2>/dev/null | head -12
