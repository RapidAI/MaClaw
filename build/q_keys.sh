set -u
DB=/data/soft/hub/data/codeclaw-hub.db
echo "== python3 =="; python3 --version 2>&1 | head -1
echo "== system_settings keys =="
sqlite3 "$DB" "select key||' | '||length(value_json)||' | '||updated_at from system_settings order by key;"
echo "== tenant_settings schema =="
sqlite3 "$DB" ".schema tenant_settings"
echo "== tenant_settings rows =="
sqlite3 "$DB" "select * from tenant_settings;" 2>&1 | cut -c1-200
