import io, csv, json, collections
CSV = r"D:\workprj\aicoder\reports\intent_head_eval_2026-12-13\intent_head_eval_191.csv"
EXTRA = r"D:\workprj\aicoder\experiments\intent_decision\data\real_extra_texts.jsonl"

corpus = list(csv.DictReader(io.open(CSV, encoding="utf-8-sig", newline="")))
print("csv rows:", len(corpus), "cols:", sorted(corpus[0].keys()))
kinds = collections.Counter(r.get("kind") for r in corpus)
print("kinds:", kinds)
known = set((r.get("text") or "").strip() for r in corpus if r.get("kind") == "user")
print("known:", len(known))
extra = [json.loads(l) for l in io.open(EXTRA, encoding="utf-8") if l.strip()]
print("extra:", len(extra))
hit = [e for e in extra if e["text"].strip() in known]
print("extras that ARE in the corpus:", len(hit))
print("sample csv texts:", [repr((r.get("text") or "")[:30]) for r in corpus[:3]])
print("sample extra texts:", [repr(e["text"][:30]) for e in extra[:3]])

# how many distinct human texts does the db really hold?
print("distinct extra:", len({e["text"].strip() for e in extra}))
