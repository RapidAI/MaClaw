#!/bin/bash
echo "=== srv startup version lines from log file ==="
grep -m5 -E "version=" /var/lib/maclaw/srv/logs/maclaw_srv.log 2>/dev/null | head -5
echo "=== srv unit ExecStart ==="
grep -E '^(ExecStart|EnvironmentFile)=' /etc/systemd/system/maclaw-srv.service 2>/dev/null
