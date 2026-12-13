# -*- coding: utf-8 -*-
"""Third teacher pass: the hard case again, but with a prompt shape that caches.

The synth3 and synth4 passes put the running task at the TOP of the prompt.
That means the long fixed part - the rules and the examples - sits behind a
different first token on every call, so vLLM's prefix cache never hits and
every call re-reads the whole prefix. Here the shared part comes first and
the task title goes last, so one prefill serves every call.

What this pass has to teach, and why it is the pass that matters:

    "帮我清除 go build" on its own is a complete new order.
    Said while the disk cleanup is running, it is an addition to it.

The two readings are the same sentence. The only thing that separates them
is the state: a task that is already running. A head that reads the
sentence alone cannot get them apart - and the real corpus is full of this
shape (24 of the 139 labelled rows are continuations that read like fresh
orders). So the corpus has to contain BOTH readings of the same kind of
line, bound to a task, so the only way to fit the data is to let the state
decide.

Each group:
    [补充]  additions that still read like complete orders
    [更正]  corrections of what the assistant already did
    [继续]  confirmations and "keep going" control words
    [进度]  status questions about the running task

The file is written incrementally: a run that is stopped still leaves the
rows it produced.
"""

import concurrent.futures
import json
import os
import re
import sys
import threading
import urllib.request
from collections import Counter

ENDPOINT = "http://127.0.0.1:8000/v1/chat/completions"
MODEL = "looped-qwen4-35b-uncensored"
OUT = "/home/znsoft/id_data/synth5.jsonl"
FEWSHOT = "/home/znsoft/id_data/fewshot.json"
PREV = ["/home/znsoft/id_data/synth3.jsonl", "/home/znsoft/id_data/synth4.jsonl"]

NEW_TASKS = 6
TASKS_PER_CALL = 40
TASK_LIMIT = 320
WORKERS = 32
PER_GROUP = 10

LOCK = threading.Lock()
OUT_LOCK = threading.Lock()
FILE = None
ROWS = []

# The teacher writes its own notes into the answer. Those notes are not
# things a person types; a model trained on them learns the teacher, not
# the person.
DROP = (
    "Let me", "我来写", "注意每条", "检查字数", "字数", "覆盖各个场景",
    "覆盖场景", "符合要求", "注意：", "说明：", "例：", "示例",
    "服务器运维：", "数据处理：", "写作类：", "可以。", "。可以",
    "重要规则", "重要：", "每组", "至少一半", "不要出现", "注意",
    # The teacher pads a short group by repeating itself, and it sometimes
    # echoes the format instruction back.
    "8-10 lines", "8 到 10 行", "8到10行",
)

# The fixed half of the prompt. Identical on every call, so vLLM's prefix
# cache serves it from the first request onwards.
PREFIX = """下面这个任务正在由一个中文桌面 AI 助手（聊天框）执行。
请你扮演这个任务的使用者，写出你在这个任务进行过程中会接着说的话。

规则：
1) 一行一句，不加编号，每条 3 到 24 个字，像真人随手打出来的。
2) 要像真人：可以省主语、可以打错字、可以只说半句。
3) 不要出现"继续做上面的""接着上面"这种指向模糊的话。
4) 每组各写 8 到 10 行。

[补充] 给这个任务补信息或加要求，本身不是一个完整的新任务。
       其中至少一半的句子要看起来像一条完整的新订单，例如
       "帮我把C盘也清理一下"、"生成一份周报"、"再买一瓶这个"、
       "重新部署一下这个服务"——因为光看句子根本分不出来，
       必须看当前有没有在办任务。
       另外一半要只说上下文（例："密码就是：xxxx"、"在内网能访问吗"）。

[更正] 纠正助手已经做出来的内容或改口要求（例："我说的是X"、"端口改成22"、
       "不对，是第二个"）。

[继续] 让助手接着做、重试、再来一遍的确认句（例："可以"、"重试"、"随便一瓶"）。

[进度] 问这个任务做到哪一步了。

例子：
[补充]
帮我把C盘也清理一下
生成一份周报
密码就是：sunion123
需要在内网访问
[更正]
我说的是第二个方案
端口改成22
[继续]
重试
随便一瓶
[进度]
现在到哪一步了
已完成哪些了

"""

TAIL = """现在这个任务正在由助手执行：
【%s】

请按上面说明里的四组分别输出，每组 8 到 10 行，一行一条，不要编号。
第一行直接写 [补充]，不要写任何前言、解释或思考过程。
"""


def chat(prompt, max_tokens=700, temperature=1.0, tries=3):
    # The teacher is a reasoning model: without this flag it writes a long
    # English preamble, burns the whole token budget and gets truncated
    # before it writes a single usable line. With it a call costs ~200
    # tokens instead of ~1400 and the answer starts on the first line.
    body = json.dumps({
        "model": MODEL,
        "messages": [{"role": "user", "content": prompt}],
        "max_tokens": max_tokens,
        "temperature": temperature,
        "chat_template_kwargs": {"enable_thinking": False},
    }).encode("utf-8")
    last = None
    for _ in range(tries):
        try:
            req = urllib.request.Request(
                ENDPOINT, data=body, headers={"Content-Type": "application/json"})
            with urllib.request.urlopen(req, timeout=420) as resp:
                return json.loads(resp.read().decode("utf-8"))["choices"][0]["message"]["content"]
        except Exception as e:
            last = e
    print("chat failed:", last, file=sys.stderr)
    return ""


def lines(text):
    out = []
    for raw in (text or "").splitlines():
        s = raw.strip()
        s = re.sub(r"^[-*\u2022\d]+[.\uff0e\)\:\u3001\s]+", "", s).strip()
        s = s.strip("\u300c\u300d\"'\u0060")
        if not s or s.startswith("#") or s.startswith("```"):
            continue
        if len(s) < 2 or len(s) > 60:
            continue
        out.append(s)
    return out


def clean_text(t):
    t = (t or "").strip()
    if not t:
        return ""
    for m in DROP:
        if m in t:
            return ""
    for sep in (" \u2014 ", " \u2013 ", " -- ", "\u3002\u6539", "\uff1f\u6539"):
        if sep in t:
            t = t.split(sep)[0].strip()
    if t.endswith((":", "\uff1a")):
        return ""
    if t.count("\uff0c") > 2 or t.count(",") > 2:
        return ""
    if len(t) < 3 or len(t) > 46:
        return ""
    return t


def clean_task(t):
    t = (t or "").strip()
    for sep in (" \u2014 ", " \u2013 ", " -- "):
        if sep in t:
            t = t.split(sep)[0].strip()
    for m in DROP:
        if m in t:
            return ""
    if len(t) < 4 or len(t) > 60:
        return ""
    return t


def add(text, action, task="", hard=0):
    t = clean_text(text)
    if not t:
        return
    tk = clean_task(task) if task else ""
    if action in ("supplement", "correction", "control") and not tk:
        return
    with LOCK:
        row = {"text": t, "action": action, "task": tk, "hard": int(hard)}
        ROWS.append(row)
        with OUT_LOCK:
            FILE.write(json.dumps(row, ensure_ascii=False) + "\n")
            FILE.flush()


GROUP_OF = {"补充": "supplement", "更正": "correction",
            "继续": "control", "进度": "status"}


def parse_groups(text):
    got = {}
    key = None
    for raw in (text or "").splitlines():
        s = raw.strip()
        m = re.match(r"^[\[\u3010]\s*(补充|更正|继续|进度)\s*[\]\u3011]\s*[:：]?\s*", s)
        if not m:
            m = re.match(r"^(补充|更正|继续|进度)\s*[:：]\s*", s)
        if m:
            key = GROUP_OF[m.group(1)]
            s = s[m.end():].strip()
            if s:
                got.setdefault(key, []).append(s)
            continue
        if key:
            for t in lines(s):
                got.setdefault(key, []).append(t)
    return got


def load_tasks():
    """The tasks the earlier passes already made, plus the real ones."""
    tasks = []
    fs = json.load(open(FEWSHOT, encoding="utf-8"))
    for t in fs.get("real_tasks", []):
        t = clean_task(t)
        if t and t not in tasks:
            tasks.append(t)
    for path in PREV:
        if not os.path.exists(path):
            continue
        for line in open(path, encoding="utf-8"):
            try:
                r = json.loads(line)
            except Exception:
                continue
            t = clean_task(r.get("task", ""))
            if t and t not in tasks:
                tasks.append(t)
    return tasks


def task_prompt(n, anchor):
    return (
        "请列出 %d 条真实用户在一个桌面 AI 助手（中文聊天框）里下达的工作订单标题。\n"
        "每条一行，不加编号，每条 6 到 30 个字，彼此不要重复或近似。\n"
        "语气像真人随手打的，可以有错别字、省略和标点缺失。\n"
        "只输出这些订单，每行一条，不要任何解释。\n"
        "参考风格（只参考风格，不要抄）：\n%s\n\n" % (n, anchor))


def main():
    global FILE
    fs = json.load(open(FEWSHOT, encoding="utf-8"))
    real_tasks = fs["real_tasks"]
    os.makedirs(os.path.dirname(OUT), exist_ok=True)
    FILE = open(OUT, "w", encoding="utf-8")

    tasks = load_tasks()
    print("seed tasks:", len(tasks), file=sys.stderr)

    # A few more task titles, so the running tasks are not all the same
    # handful of topics.
    anchors = ["\n".join("- " + t for t in real_tasks[i:i + 18])
               for i in range(0, len(real_tasks), 18)] or ["- 写一份周报"]
    with concurrent.futures.ThreadPoolExecutor(max_workers=6) as ex:
        calls = [task_prompt(TASKS_PER_CALL, anchors[i % len(anchors)])
                 for i in range(NEW_TASKS)]
        for res in ex.map(chat, calls):
            for t in lines(res):
                t = clean_task(t)
                if t and t not in tasks:
                    tasks.append(t)
    tasks = tasks[:TASK_LIMIT]
    print("tasks:", len(tasks), file=sys.stderr)
    if not tasks:
        return 1

    def one_task(task):
        got = parse_groups(chat(PREFIX + TAIL % task, max_tokens=1400))
        out = []
        for action, items in got.items():
            for t in items[:PER_GROUP]:
                out.append((t, action, task))
        return out

    with concurrent.futures.ThreadPoolExecutor(max_workers=WORKERS) as ex:
        for res in ex.map(one_task, tasks):
            for t, action, task in res:
                add(t, action, task, hard=1 if action == "supplement" else 0)
            print("rows:", len(ROWS), file=sys.stderr, flush=True)

    FILE.close()
    seen = set()
    uniq = []
    for r in ROWS:
        k = (r["text"], r["action"])
        if k in seen:
            continue
        seen.add(k)
        uniq.append(r)
    with open(OUT, "w", encoding="utf-8") as f:
        for r in uniq:
            f.write(json.dumps(r, ensure_ascii=False) + "\n")
    print("wrote", len(uniq), OUT, file=sys.stderr)
    print(dict(Counter(r["action"] for r in uniq)), file=sys.stderr)
    print("distinct tasks:", len({r["task"] for r in uniq if r["task"]}), file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
