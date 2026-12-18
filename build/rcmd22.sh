for F in /var/lib/maclaw/srv/tenants/*/users/*/config/app_config.json; do
  if grep -q 'codegen' "$F" 2>/dev/null; then
    echo "=== $F ==="
    cp "$F" /tmp/ownercfg.json
    chmod 644 /tmp/ownercfg.json
    echo "bytes=$(wc -c < /tmp/ownercfg.json)"
    grep -o '"maclaw_llm_url"[^,]*' /tmp/ownercfg.json | head -2
    grep -o '"maclaw_llm_model"[^,]*' /tmp/ownercfg.json | head -2
    grep -o '"maclaw_go_llm_mode"[^,]*' /tmp/ownercfg.json | head -2
    grep -o '"hub_role_models"[^]]*]' /tmp/ownercfg.json | head -1
    grep -o '"maclaw_hub_bot_roles"[^]]*]' /tmp/ownercfg.json | head -1
    grep -o '"remote_hub_url"[^,]*' /tmp/ownercfg.json | head -1
    grep -o '"current_provider"[^,]*' /tmp/ownercfg.json | head -2
    grep -o '"name":"[^"]*","url":"[^"]*"' /tmp/ownercfg.json | head -6
  fi
done
