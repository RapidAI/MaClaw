set -u
echo "=== nginx access log: DELETE /api/v1/bots around 13:08-13:11 ==="
grep -a "14/Dec/2026:13:0[89]|14/Dec/2026:13:10" /var/log/nginx/hub.maclaw.top.access.log 2>/dev/null | grep -a -i "bots" | cut -c1-300
echo
echo "=== all DELETE requests to bots today ==="
grep -a "DELETE" /var/log/nginx/hub.maclaw.top.access.log 2>/dev/null | grep -a -i "bot" | tail -20 | cut -c1-300
echo
echo "=== UA distribution for those ==="
grep -a "DELETE" /var/log/nginx/hub.maclaw.top.access.log 2>/dev/null | grep -a -i "bot" | tail -5 | awk '{print $NF}' 
