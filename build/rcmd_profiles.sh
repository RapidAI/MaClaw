
echo "=== node srv owner config: profiles raw ==="
CFG=/var/lib/maclaw/srv/tenants/tenant_b50e4314-2315-4c2c-82db-5b7744ea98f0/users/user_e2c35410-4b05-47ee-8229-77224042e7d1/config/app_config.json
python3 -c "" 2>/dev/null || true
tr ',' '\n' < "$CFG" | grep -nE 'maclaw_llm_profiles|foreground|background|computer_use|grounder|decision|provider_id|inherit_hub|model|maclaw_bot_llm_mode|maclaw_go_llm_mode|maclaw_hub_bot_roles|model_routes|auxiliary' | head -80
echo
echo "=== botnode link state to Hub ==="
grep -oE 'https://[^"]*' /var/lib/maclaw/botnode.json | head -3
echo
echo "=== node srv: any instance record for owner? ==="
find /var/lib/maclaw/srv/tenants/tenant_b50e4314-2315-4c2c-82db-5b7744ea98f0/users/user_e2c35410-4b05-47ee-8229-77224042e7d1 -maxdepth 2 -type d | head -20
echo
echo "=== node srv: 12-10 bot-intake lines (proves it served this owner then) ==="
grep -n "bot-intake" /var/lib/maclaw/srv/logs/maclaw_srv.log | tail -3
