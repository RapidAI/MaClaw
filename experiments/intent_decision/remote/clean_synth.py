import io, json, collections, re

PATH = r"D:\workprj\aicoder\experiments\intent_decision\data\synth.jsonl"
OUT = r"D:\workprj\aicoder\experiments\intent_decision\data\synth_clean.jsonl"

# The teacher writes its own notes into the answer. Those notes are not
# things a person types, and a model trained on them learns the teacher,
# not the person.
DROP = (
    "Let me", "我来写", "长度", "注意每条", "检查字数", "字数", "覆盖各个场景",
    "覆盖场景", "改写", "不含", "符合要求", "注意：", "说明：", "例：", "示例",
    "服务器运维：", "数据处理：", "写作类：", "可以。", "。可以", "？可以",
    "场景。", "字。", "行。", "条。",
)


def clean_text(t):
    t = (t or "").strip()
    if not t:
        return ""
    for m in DROP:
        if m in t:
            return ""
    # the teacher annotates its own line: keep the utterance, drop the note
    for sep in (" — ", " – ", " -- ", "。改", "？改"):
        if sep in t:
            t = t.split(sep)[0].strip()
    if t.endswith(("：", ":")):
        return ""
    if t.count("，") > 2 or t.count(",") > 2:
        return ""
    if len(t) < 3 or len(t) > 46:
        return ""
    return t


def clean_task(t):
    t = (t or "").strip()
    for sep in (" — ", " – ", " -- "):
        if sep in t:
            t = t.split(sep)[0].strip()
    for m in DROP:
        if m in t:
            return ""
    if len(t) < 4 or len(t) > 60:
        return ""
    return t


rows = [json.loads(l) for l in io.open(PATH, encoding="utf-8") if l.strip()]
before = dict(collections.Counter(r["action"] for r in rows))
seen = set()
out = []
for r in rows:
    t = clean_text(r.get("text"))
    if not t:
        continue
    task = clean_task(r.get("task")) if r.get("task") else ""
    action = r.get("action", "")
    if action in ("supplement", "correction", "control") and not task:
        continue
    key = (t, action)
    if key in seen:
        continue
    seen.add(key)
    out.append({"text": t, "action": action, "task": task})

with io.open(OUT, "w", encoding="utf-8") as f:
    for r in out:
        f.write(json.dumps(r, ensure_ascii=False) + "\n")
print("before:", before)
print("after: ", dict(collections.Counter(r["action"] for r in out)), "total", len(out))
print("distinct tasks:", len({r["task"] for r in out if r["task"]}))
for a in ["new","supplement","correction","control","status","chat"]:
    ex = [r for r in out if r["action"] == a][:5]
    print("---", a)
    for r in ex:
        print("   ", r["text"][:44], "|", (r.get("task") or "")[:40])
