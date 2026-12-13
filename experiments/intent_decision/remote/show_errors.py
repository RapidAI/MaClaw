import io, json, os, csv

DATA = r"D:\workprj\aicoder\experiments\intent_decision\data"
ART = r"D:\workprj\aicoder\experiments\intent_decision\artifacts"
CSV = r"D:\workprj\aicoder\reports\intent_head_eval_2026-12-13\intent_head_eval_191.csv"

rep = json.load(io.open(os.path.join(ART, "local_errreport.json"), encoding="utf-8"))
rows = list(csv.DictReader(io.open(CSV, encoding="utf-8-sig", newline="")))
byidx = {r["idx"]: r for r in rows}
tasks = {r["id"]: r["text"] for r in map(json.loads, io.open(os.path.join(DATA, "task_texts.jsonl"), encoding="utf-8"))}
utts = {r["id"]: r["text"] for r in map(json.loads, io.open(os.path.join(DATA, "utt_texts.jsonl"), encoding="utf-8"))}

print("%-5s %-4s %-10s %-10s %-6s %-40s %-30s" % ("idx","amb","gold","pred","conf","text","task"))
for e in rep["errors"]:
    r = byidx.get(e["idx"], {})
    t = (r.get("text") or "")[:40].replace("\n", " ")
    st = e.get("state") or []
    stext = (tasks.get(st[0], "") if st else "")[:30]
    print("%-5s %-4s %-10s %-10s %-6s %-40s %-30s" % (e["idx"], "A" if e["ambiguous"] else "", e["gold"], e["pred"], e["conf"], t, stext))
