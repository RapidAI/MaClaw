import io, json, collections
PATH = r"D:\workprj\aicoder\experiments\intent_decision\data\synth_clean.jsonl"
rows = [json.loads(l) for l in io.open(PATH, encoding="utf-8") if l.strip()]
for r in rows:
    t = (r.get("task") or "").strip()
    for sep in (" —", " –", " --"):
        if t.endswith(sep):
            t = t[: -len(sep)].strip()
    r["task"] = t
with io.open(PATH, "w", encoding="utf-8") as f:
    for r in rows:
        f.write(json.dumps(r, ensure_ascii=False) + "\n")
print("cleaned", len(rows))
