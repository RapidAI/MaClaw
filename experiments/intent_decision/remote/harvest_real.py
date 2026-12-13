import io, json, os, re, sqlite3, collections, sys

DB = r"C:\Users\ma139\.maclaw\data\ai_assistant_conversation.db"
DATA = r"D:\workprj\aicoder\experiments\intent_decision\data"
OUT = os.path.join(DATA, "real_user_texts.jsonl")

con = sqlite3.connect("file:" + DB + "?mode=ro", uri=True)
cur = con.cursor()
rows = cur.execute("select session_id, cast(content_text as blob), ts_ns from conversation_entries where role = 'user'").fetchall()
print("user rows:", len(rows))

# engine-injected text: not a person typing
def injected(t):
    s = t.strip()
    if not s:
        return True
    if s.startswith("[") and s.endswith("]"):
        return True
    if s.startswith("goal:") or s.startswith("goal："):
        return True
    if "\u3014" in s[:6] or "\u3015" in s[:6]:
        return True
    if s.startswith("Continue the user's task"):
        return True
    if s.startswith("You are "):
        return True
    return False

human = {}
for sid, blob, ts in rows:
    if isinstance(blob, (bytes, bytearray)):
        t = blob.decode("utf-8", "replace")
    else:
        t = blob or ""
    t = t.strip()
    if not t or injected(t):
        continue
    if len(t) > 400:
        continue
    key = t
    rec = human.get(key)
    if rec is None or ts < rec["ts"]:
        human[key] = {"text": t, "session": sid, "ts": ts}
print("distinct human texts:", len(human))

# the eval corpus
corpus = []
p = r"C:\Users\ma139\MaClaw\Bot 1\utterances.jsonl"
with io.open(p, encoding="utf-8") as f:
    for line in f:
        line = line.strip()
        if line:
            corpus.append(json.loads(line))
print("corpus rows:", len(corpus))
ctexts = set()
for c in corpus:
    if c.get("kind") == "user":
        ctexts.add((c.get("text") or "").strip())
print("corpus user texts:", len(ctexts))

extra = [v for k, v in human.items() if k not in ctexts]
print("in db but not in the corpus:", len(extra))

with io.open(OUT, "w", encoding="utf-8") as f:
    for v in sorted(extra, key=lambda x: x["ts"]):
        f.write(json.dumps(v, ensure_ascii=False) + "\n")
print("wrote", len(extra), "->", OUT)
for v in sorted(extra, key=lambda x: x["ts"])[:40]:
    print("  ", v["session"][:40], "|", v["text"][:70].replace("\n", " "))
