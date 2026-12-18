#!/bin/bash
echo "=== last srv version lines ==="
grep -E "version=" /var/lib/maclaw/srv/logs/maclaw_srv.log 2>/dev/null | tail -3
