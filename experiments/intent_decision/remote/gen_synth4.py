# -*- coding: utf-8 -*-
"""Generate a large, balanced, state-aware teacher corpus on the DGX Spark.

The real GUI corpus holds ~180 distinct human utterances and 139 labelled
ones. That cannot train a text prior that generalises: the recorded fixed
linear head needed a 487-row synthetic seed set to reach 0.77 on the real
rows. This corpus is the same idea at a larger scale, anchored on the real
utterances for style.

What the corpus has to teach
----------------------------
1. The text prior of every action: what a NEW order looks like versus what
   an ADDITION, a CORRECTION, a CONTROL word and a CHAT line looks like.
2. Hard cases a naive prior gets wrong:
   - short noun-phrase orders ("北京天气", "生成pdf") that look like the
     fragments a continuation uses - the prior must not read "short" as
     "fragment";
   - new orders that contain "不是" / "改成" / "不要" as an internal
     clarification ("这是更新，不是新安装");
   - continuations that never repeat a word of the task they belong to
     ("需要在内网访问");
   - confirmations that look like chat ("可以", "随便一瓶") but drive the
     task;
   - corrections that read as a statement ("我说的是 X", "端口改成 22").
3. A task title per continuation, so the state is known by construction and
   the pointer can be supervised.

Output rows: {"text", "action", "task", "hard"}
  action in {new, supplement, correction, control, status, chat}
  task   = the running task the utterance belongs to, "" when standalone
  hard   = 1 when the row is a deliberately confusable case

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
OUT = "/home/znsoft/id_data/synth4.jsonl"
FEWSHOT = "/home/znsoft/id_data/fewshot.json"

NTASKS = 150
TASKS_PER_CALL = 38
TASKS_CALLS = 4
NEW_CALLS = 0
NEW_PER_CALL = 60
CHAT_CALLS = 0
CHAT_PER_CALL = 50
WORKERS = 8

LOCK = threading.Lock()
OUT_LOCK = threading.Lock()
FILE = None

# The teacher writes its own notes into the answer. Those notes are not
# things a person types; a model trained on them learns the teacher, not
# the person.
DROP = (
    "Let me", "我来写", "注意每条", "检查字数", "字数", "覆盖各个场景",
    "覆盖场景", "符合要求", "注意：", "说明：", "例：", "示例",
    "服务器运维：", "数据处理：", "写作类：", "可以。", "。可以",
    "重要规则", "重要：", "每组", "至少一半", "不要出现", "注意",
)


def chat(prompt, max_tokens=1400, temperature=1.0, tries=3):
    body = json.dumps({
        "model": MODEL,
        "messages": [{"role": "user", "content": prompt}],
        "max_tokens": max_tokens,
        "temperature": temperature,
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


ROWS = []

SCENARIOS = [
    "\u670d\u52a1\u5668\u8fd0\u7ef4\u4e0e\u90e8\u7f72",
    "\u6587\u6863\u3001\u8bba\u6587\u4e0e\u6f14\u793a\u6587\u7a3f",
    "\u7f16\u7a0b\u4e0e\u4ee3\u7801\u4fee\u6539",
    "\u6570\u636e\u5206\u6790\u4e0e\u56fe\u8868",
    "\u51fa\u884c\u3001\u8d2d\u7269\u4e0e\u751f\u6d3b",
    "\u5199\u4f5c\u3001\u6f14\u793a\u4e0e\u65e5\u7a0b",
    "\u5b66\u4e60\u3001\u6559\u80b2\u4e0e\u8bfe\u7a0b",
    "\u5a92\u4f53\u3001\u97f3\u9891\u4e0e\u56fe\u7247",
]


def task_prompt(n, scenario, anchor):
    return (
        "\u8bf7\u5217\u51fa %d \u6761\u771f\u5b9e\u7528\u6237\u5728\u4e00\u4e2a\u684c\u9762 AI \u52a9\u624b\uff08\u4e2d\u6587 GUI \u804a\u5929\u6846\uff09\u91cc\u4e0b\u8fbe\u7684\u5de5\u4f5c\u8ba2\u5355\u6807\u9898\u3002\n"
        "\u6bcf\u6761\u4e00\u884c\uff0c\u4e0d\u52a0\u7f16\u53f7\uff0c\u6bcf\u6761 6 \u5230 30 \u4e2a\u5b57\uff0c\u5f7c\u6b64\u4e0d\u8981\u91cd\u590d\u6216\u8fd1\u4f3c\u3002\n"
        "\u573a\u666f\u9650\u5b9a\u5728\uff1a%s\n"
        "\u8bed\u6c14\u50cf\u771f\u4eba\u968f\u624b\u6253\u7684\uff0c\u53ef\u4ee5\u6709\u9519\u522b\u5b57\u3001\u7701\u7565\u548c\u6807\u70b9\u7f3a\u5931\u3002\n"
        "\u53ea\u8f93\u51fa\u8fd9\u4e9b\u8ba2\u5355\uff0c\u6bcf\u884c\u4e00\u6761\uff0c\u4e0d\u8981\u4efb\u4f55\u89e3\u91ca\u3002\n"
        "\u53c2\u8003\u98ce\u683c\uff08\u53ea\u53c2\u8003\u98ce\u683c\uff0c\u4e0d\u8981\u6284\uff09\uff1a\n%s\n\n"
        % (n, scenario, anchor))


def bound_prompt(task, shots):
    return (
        "\\u4e0b\\u9762\\u8fd9\\u4e2a\\u4efb\\u52a1\\u6b63\\u5728\\u7531\\u52a9\\u624b\\u6267\\u884c\\uff1a\\n\\u3010%s\\u3011\\n\\n"
        "\\u8bf7\\u5199\\u51fa\\u7528\\u6237\\u5728\\u8fd9\\u4e2a\\u4efb\\u52a1\\u8fdb\\u884c\\u8fc7\\u7a0b\\u4e2d\\u63a5\\u7740\\u8bf4\\u7684\\u8bdd\\uff0c\\u5206\\u56db\\u7ec4\\uff0c\\u6bcf\\u7ec4\\u591a\\u5c11\\u6761\\u81ea\\u5df1\\u51b3\\u5b9a\\uff0c\\u6bcf\\u6761\\u4e00\\u884c\\uff0c\\u4e0d\\u52a0\\u7f16\\u53f7\\uff0c\\u6bcf\\u6761 3 \\u5230 20 \\u4e2a\\u5b57\\uff0c\\u8981\\u50cf\\u771f\\u4eba\\u968f\\u624b\\u6253\\u7684\\u3002\\n\\n"
        "[\\u8865\\u5145] \\u7ed9\\u4efb\\u52a1\\u8865\\u4fe1\\u606f\\u6216\\u52a0\\u8981\\u6c42\\u7684\\uff0c\\u672c\\u8eab\\u4e0d\\u662f\\u4e00\\u4e2a\\u5b8c\\u6574\\u65b0\\u4efb\\u52a1\\uff08\\u4f8b\\uff1a%s\\uff09\\n"
        "[\\u66f4\\u6b63] \\u7ea0\\u6b63\\u52a9\\u624b\\u7406\\u89e3\\u6216\\u6539\\u53e3\\u8981\\u6c42\\u7684\\uff08\\u4f8b\\uff1a%s\\uff09\\n"
        "[\\u7ee7\\u7eed] \\u8ba9\\u52a9\\u624b\\u63a5\\u7740\\u505a\\u3001\\u91cd\\u8bd5\\u3001\\u518d\\u6765\\u4e00\\u904d\\u7684\\uff08\\u4f8b\\uff1a%s\\uff09\\n"
        "[\\u8fdb\\u5ea6] \\u95ee\\u8fd9\\u4e2a\\u4efb\\u52a1\\u505a\\u5230\\u54ea\\u4e00\\u6b65\\u4e86\\uff08\\u4f8b\\uff1a%s\\uff09\\n\\n"
        "\\u6700\\u91cd\\u8981\\u7684\\u4e00\\u6761\\uff1a\\u8865\\u5145\\u548c\\u66f4\\u6b63\\u90a3\\u4e24\\u7ec4\\u91cc\\uff0c\\u81f3\\u5c11\\u4e00\\u534a\\u662f\\u770b\\u8d77\\u6765\\u4e5f\\u50cf\\u4e00\\u6761\\u5b8c\\u6574\\u65b0\\u8ba2\\u5355\\u7684\\u53e5\\u5b50\\uff08\\u4f8b\\u5982\\u201c\\u5e2e\\u6211\\u628a C \\u76d8\\u4e5f\\u6e05\\u7406\\u4e00\\u4e0b\\u201d\\u201c\\u751f\\u6210\\u4e00\\u4efd\\u5468\\u62a5\\u201d\\u201c\\u628a\\u7ed3\\u679c\\u5bfc\\u51fa\\u6210 pdf\\u201d\\u201c\\u518d\\u5e2e\\u6211\\u4e70\\u4e00\\u74f6\\u8fd9\\u4e2a\\u201d\\uff09\\uff0c\\u56e0\\u4e3a\\u771f\\u5b9e\\u7684\\u8865\\u5145\\u5f80\\u5f80\\u5c31\\u662f\\u8fd9\\u6837\\u2014\\u2014\\u5149\\u770b\\u53e5\\u5b50\\u5206\\u4e0d\\u51fa\\u6765\\uff0c\\u5fc5\\u987b\\u770b\\u6709\\u6ca1\\u6709\\u5728\\u529e\\u4efb\\u52a1\\u3002\\n"
        "\\u53e6\\u5916\\uff1a\\u8865\\u5145\\u91cc\\u8981\\u6709\\u4e00\\u4e9b\\u5f88\\u77ed\\u7684\\u3001\\u4e0d\\u91cd\\u590d\\u4efb\\u52a1\\u91cc\\u5b57\\u773c\\u7684\\u53e5\\u5b50\\uff08\\u4f8b\\u5982\\u201c\\u5bc6\\u7801\\u5c31\\u662f\\uff1axxx\\u201d\\u201c\\u9700\\u8981\\u5728\\u5185\\u7f51\\u8bbf\\u95ee\\u201d\\uff09\\uff1b\\u66f4\\u6b63\\u91cc\\u8981\\u6709\\u50cf\\u65b0\\u8ba2\\u5355\\u7684\\u53e5\\u5b50\\uff08\\u4f8b\\u5982\\u201c\\u7aef\\u53e3\\u6539\\u6210 22\\u201d\\u201c\\u7528\\u7b2c\\u4e8c\\u6bb5\\u66ff\\u6362\\u7b2c\\u4e00\\u6bb5\\u201d\\uff09\\u3002\\n"
        "\\u7ee7\\u7eed\\u7ec4\\u91cc\\u8981\\u5305\\u542b\\u786e\\u8ba4\\u53e5\\uff08\\u4f8b\\u5982\\u201c\\u53ef\\u4ee5\\u201d\\u201c\\u968f\\u4fbf\\u4e00\\u74f6\\u201d\\uff09\\u3002\\n\\n"
        % (task, shots["supplement"], shots["correction"], shots["control"], "\\u73b0\\u5728\\u5230\\u54ea\\u4e00\\u6b65\\u4e86"))

def new_prompt(n, scenario, anchor):
    return (
        "\u8bf7\u5199\u51fa %d \u6761\u771f\u5b9e\u7528\u6237\u5728\u4e00\u4e2a\u684c\u9762 AI \u52a9\u624b\uff08\u4e2d\u6587 GUI \u804a\u5929\u6846\uff09\u91cc\u4e0b\u8fbe\u7684\u5b8c\u6574\u5de5\u4f5c\u8ba2\u5355\u3002\n"
        "\u6bcf\u6761\u4e00\u884c\uff0c\u4e0d\u52a0\u7f16\u53f7\uff0c\u6bcf\u6761 4 \u5230 40 \u4e2a\u5b57\uff0c\u6bcf\u6761\u90fd\u662f\u80fd\u72ec\u7acb\u6210\u7acb\u7684\u5b8c\u6574\u4efb\u52a1\u3002\n"
        "\u573a\u666f\u9650\u5b9a\u5728\uff1a%s\n"
        "\u5176\u4e2d\u8981\u6709\u4e00\u4e9b\u5f88\u77ed\u7684\u8ba2\u5355\uff08\u4e24\u4e09\u4e2a\u8bcd\u5c31\u591f\uff0c\u4f8b\u5982\u201c\u5317\u4eac\u5929\u6c14\u201d\u201c\u6e05\u7406\u7cfb\u7edf\u201d\u201c\u751f\u6210pdf\u201d\u8fd9\u79cd\uff09\uff0c"
        "\u4e5f\u8981\u6709\u4e00\u4e9b\u8ba2\u5355\u91cc\u5e26\u201c\u4e0d\u662f\u201d\u201c\u6539\u6210\u201d\u201c\u4e0d\u8981\u201d\u8fd9\u79cd\u81ea\u6211\u6f84\u6e05\u7684\u8bf4\u6cd5\uff08\u4f8b\u5982\u201c\u8fd9\u662f\u66f4\u65b0\uff0c\u4e0d\u662f\u65b0\u5b89\u88c5\u201d\uff09\u3002\n"
        "\u53ea\u8f93\u51fa\u8ba2\u5355\uff0c\u6bcf\u884c\u4e00\u6761\uff0c\u4e0d\u8981\u89e3\u91ca\u3002\n"
        "\u53c2\u8003\u98ce\u683c\uff08\u53ea\u53c2\u8003\u98ce\u683c\uff0c\u4e0d\u8981\u6284\uff09\uff1a\n%s\n\n"
        % (n, scenario, anchor))


def chat_prompt(n, anchor):
    return (
        "\u8bf7\u5199\u51fa %d \u6761\u771f\u5b9e\u7528\u6237\u5728\u4e00\u4e2a\u4e2d\u6587 AI \u52a9\u624b\u804a\u5929\u6846\u91cc\u8bf4\u7684\u95f2\u804a\u8bdd\uff0c\u4e0d\u662f\u5de5\u4f5c\u8ba2\u5355\uff0c\u53ea\u662f\u642d\u8bdd\u6216\u968f\u53e3\u63d0\u95ee\u3002\n"
        "\u6bcf\u6761\u4e00\u884c\uff0c\u4e0d\u52a0\u7f16\u53f7\uff0c\u6bcf\u6761 2 \u5230 14 \u4e2a\u5b57\uff0c\u50cf\u771f\u4eba\u968f\u624b\u6253\u7684\u3002\n"
        "\u4f8b\u5982\uff1a\n%s\n\n" % (n, anchor))


GROUP_OF = {"\u8865\u5145": "supplement", "\u66f4\u6b63": "correction",
            "\u7ee7\u7eed": "control", "\u8fdb\u5ea6": "status"}


def parse_bound(text):
    got = {}
    key = None
    for raw in (text or "").splitlines():
        s = raw.strip()
        m = re.match(r"^\[(\u8865\u5145|\u66f4\u6b63|\u7ee7\u7eed|\u8fdb\u5ea6)\]\s*", s)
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


def main():
    global FILE
    fs = json.load(open(FEWSHOT, encoding="utf-8"))
    shots = fs["shots"]
    real_tasks = fs["real_tasks"]
    os.makedirs(os.path.dirname(OUT), exist_ok=True)
    FILE = open(OUT, "w", encoding="utf-8")

    # ---- 1. the running tasks -------------------------------------------
    tasks = []
    anchors = ["\n".join("- " + t for t in real_tasks[i:i + 18])
               for i in range(0, len(real_tasks), 18)]
    calls = []
    for i in range(TASKS_CALLS):
        scenario = SCENARIOS[i % len(SCENARIOS)]
        anchor = anchors[i % len(anchors)]
        calls.append(task_prompt(TASKS_PER_CALL, scenario, anchor))
    with concurrent.futures.ThreadPoolExecutor(max_workers=6) as ex:
        for res in ex.map(chat, calls):
            for t in lines(res):
                t = clean_task(t)
                if t and t not in tasks:
                    tasks.append(t)
    tasks = tasks[:NTASKS]
    print("tasks:", len(tasks), file=sys.stderr)
    if not tasks:
        return 1

    # ---- 2. the continuations -------------------------------------------
    def one_task(task):
        got = parse_bound(chat(bound_prompt(task, shots), max_tokens=1100))
        out = []
        for action, items in got.items():
            for t in items[:10]:
                out.append((t, action, task))
        return out

    with concurrent.futures.ThreadPoolExecutor(max_workers=WORKERS) as ex:
        for res in ex.map(one_task, tasks):
            for t, action, task in res:
                add(t, action, task, hard=0)
    print("bound done:", len(ROWS), file=sys.stderr)

    # ---- 3. standalone orders and chat lines -----------------------------
    def bulk(prompt, n):
        out = []
        with concurrent.futures.ThreadPoolExecutor(max_workers=6) as ex:
            futs = [ex.submit(chat, prompt, 1400, 1.0) for _ in range(n)]
            for f in futs:
                out.extend(lines(f.result()))
        return out

    new_anchor = "\n".join("- " + t for t in shots["task"][:10])
    for i in range(NEW_CALLS):
        scenario = SCENARIOS[i % len(SCENARIOS)]
        for t in bulk(new_prompt(NEW_PER_CALL, scenario, new_anchor), 1):
            add(t, "new", "", hard=0)
    print("new done:", len(ROWS), file=sys.stderr)

    chat_anchor = "\n".join("- " + t for t in shots["smalltalk"][:4])
    for i in range(CHAT_CALLS):
        for t in bulk(chat_prompt(CHAT_PER_CALL, chat_anchor), 1):
            add(t, "chat", "", hard=0)
    print("chat done:", len(ROWS), file=sys.stderr)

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
