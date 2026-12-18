set -u
DB=/data/soft/hub/data/codeclaw-hub.db
echo "=== bots table schema ==="
sqlite3 $DB ".schema bots" 2>/dev/null | head -40
echo
echo "=== bots rows ==="
sqlite3 -header -line $DB "SELECT id, name, node_id, hub_user_id, hub_tenant_id, status, created_at FROM bots ORDER BY created_at DESC LIMIT 10;" 2>/dev/null | head -120
