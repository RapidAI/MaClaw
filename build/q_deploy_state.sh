set -u
echo "=== binary now ==="
ls -la /data/soft/hub/maclaw-hub
echo "=== staged tmp ==="
ls -la /tmp/maclaw-hub-* 2>/dev/null | tail -3
echo "=== running ==="
ps -eo pid,lstart,cmd | grep -E '[m]aclaw-hub' | head -3
echo "=== version now ==="
curl -fsS --max-time 6 http://127.0.0.1:9399/version || echo "probe failed"
echo
