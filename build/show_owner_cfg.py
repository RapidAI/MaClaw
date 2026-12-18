import json, re
d = json.load(open(r"F:\workprj\MaClaw\build\ownercfg.json", encoding="utf-8"))
app = d.get("app_config", d)
def scrub(o):
    if isinstance(o, dict):
        out = {}
        for k, v in o.items():
            if re.search(r"^(maclaw_llm_key|key|secret|token|password)$", k, re.I) and isinstance(v, str) and v:
                out[k] = "<present len=%d>" % len(v)
            else:
                out[k] = scrub(v)
        return out
    if isinstance(o, list):
        return [scrub(x) for x in o]
    return o

print("mode:", app.get("maclaw_go_llm_mode"))
print("current_provider:", app.get("maclaw_llm_current_provider"))
print("flat url:", app.get("maclaw_llm_url"))
print("flat model:", app.get("maclaw_llm_model"))
print()
print("providers:")
for p in (app.get("maclaw_llm_providers") or []):
    print("  ", json.dumps(scrub(p), ensure_ascii=False))
print()
print("profiles (role pins):")
print(json.dumps(scrub(app.get("maclaw_llm_profiles") or {}), ensure_ascii=False, indent=2)[:2500])
print()
print("hub_role_models:", json.dumps(scrub(app.get("hub_role_models") or {}), ensure_ascii=False))
print("maclaw_hub_bot_roles:", json.dumps(scrub(app.get("maclaw_hub_bot_roles") or {}), ensure_ascii=False))
print("auxiliary_llm:", json.dumps(scrub(app.get("auxiliary_llm") or {}), ensure_ascii=False))
print("remote_hub_url:", app.get("remote_hub_url"))
