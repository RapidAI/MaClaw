import io, json, os, re, sqlite3, csv, collections

DB = r"C:\Users\ma139\.maclaw\data\ai_assistant_conversation.db"
DATA = r"D:\workprj\aicoder\experiments\intent_decision\data"
CSV = r"D:\workprj\aicoder\reports\intent_head_eval_2026-12-13\intent_head_eval_191.csv"
OUT = os.path.join(DATA, "real_extra_texts.jsonl")

INJECT_MARKERS = (
    "\u3014MCP", "\u3014\u7cfb\u7edf", "[\u7cfb\u7edf]", "\u3015",
    "[...", "\u3014", "\u3015",
)

def injected(t):
    s = t.strip()
    if not s:
        return True
    if s.startswith("["):
        return True
    if s.startswith("\u3014") or s.startswith("\u3015"):
        return True
    for m in INJECT_MARKERS:
        if m in s[:40]:
            return True
    if s.startswith("goal:") or s.startswith("goal\uff1a"):
        return True
    if s.startswith("Continue the user"):
        return True
    if s.startswith("You are ") or s.startswith("<read-files>"):
        return True
    if "\u7528\u6237\u5df2\u5728\u672c\u4efb\u52a1\u5185" in s[:40]:
        return True
    if len(s) > 300:
        return True
    return False

con = sqlite3.connect("file:" + DB + "?mode=ro", uri=True)
cur = con.cursor()
rows = cur.execute("select session_id, cast(content_text as blob), ts_ns from conversation_entries where role = 'user'").fetchall()
human = {}
for sid, blob, ts in rows:
    t = blob.decode("utf-8", "replace") if isinstance(blob, (bytes, bytearray)) else (blob or "")
    t = t.strip()
    # the store keeps the role on its own line: "user\n\n\n\n<text>"
    if "\n" in t[:24]:
        head, rest = t.split("\n", 1)
        if head.strip().lower() in ("user", "human", "\u7528\u6237"):
            t = rest.strip()
    if not t or injected(t):
        continue
    rec = human.get(t)
    if rec is None or ts < rec["ts"]:
        human[t] = {"text": t, "session": sid, "ts": ts}
print("distinct human-ish texts in the db:", len(human))

# the labelled corpus
corpus = list(csv.DictReader(io.open(CSV, encoding="utf-8-sig", newline="")))
known = set()
for c in corpus:
    if c.get("kind") == "user":
        known.add((c.get("text") or "").strip())
print("corpus human texts:", len(known))

extra = []
for t, v in human.items():
    if t in known:
        continue
    extra.append(v)
extra.sort(key=lambda x: x["ts"])
print("not in the labelled corpus:", len(extra))

with io.open(OUT, "w", encoding="utf-8") as f:
    for v in extra:
        f.write(json.dumps(v, ensure_ascii=False) + "\n")
print("wrote", len(extra), "->", OUT)
for v in extra:
    print("  ", v["text"][:90].replace("\n", " "))
