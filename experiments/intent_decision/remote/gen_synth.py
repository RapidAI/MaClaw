#!/usr/bin/env python3
"""Generate a balanced, state-aware synthetic corpus with the local teacher LLM.

The real corpus on this machine holds only ~180 distinct human utterances,
which is not enough to train a probe that generalises (the fixed linear head
was trained on a 487-row synthetic seed set). The DGX Spark serves
Qwen4-35B-A3B, so the seed set is generated here, anchored on the real
utterances so the style matches what people actually type in the GUI.

Output rows: {"text", "action", "task"}
  action in {new, supplement, correction, control, status, chat}
  task   = the running task the utterance belongs to, "" when standalone
"""

import concurrent.futures
import json
import os
import random
import re
import sys
import urllib.request

ENDPOINT = "http://127.0.0.1:8000/v1/chat/completions"
MODEL = "looped-qwen4-35b-uncensored"
OUT = "/home/znsoft/id_data/synth.jsonl"
FEWSHOT = "/home/znsoft/id_data/fewshot.json"
NTASKS = 150


def chat(prompt, max_tokens=1600, temperature=0.95, tries=3):
    body = json.dumps({"model": MODEL, "messages": [{"role": "user", "content": prompt}], "max_tokens": max_tokens, "temperature": temperature}).encode("utf-8")
    last = None
    for _ in range(tries):
        try:
            req = urllib.request.Request(ENDPOINT, data=body, headers={"Content-Type": "application/json"})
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
        s = s.strip("\u300c\u300d\"'`")
        if not s or s.startswith("#") or s.startswith("```"):
            continue
        if len(s) < 2 or len(s) > 60:
            continue
        out.append(s)
    return out


TASK_PROMPT = ("请列出 %d 条真实用户在一个桌面 AI 助手（中文 GUI 聊天框）里下达的工作订单。\n"
               "每条一行，不加编号，每条 15 到 40 个字，之间不要有相似项。\n"
               "场景要杂：服务器运维、文档处理、代码、数据分析、出行购物、写作、日程。\n"
               "语气像真人随手打的，可以有错别字和省略。\n"
               "参考这些真实例子（只参考风格，不要抄）：\n%s\n\n")

BOUND_PROMPT = ("下面这个任务正在由助手执行：\n【{task}】\n\n"
                "请写出用户在这个任务进行过程中接着说的话，分四组，每组 5 条，每条一行，不加编号，每条 3 到 18 个字，要像真人随手打的。\n\n"
                "[补充] 给任务补信息或加要求的，不是一个完整新任务（例：{sup}）\n"
                "[更正] 纠正助手理解或改口要求的（例：{cor}）\n"
                "[继续] 让助手接着做、重试、再来一遍的（例：{ctl}）\n"
                "[进度] 问这个任务做到哪一步了（例：{sta}）\n\n"
                "重要：补充和更正那两组里，至少两条不要出现任务里的字眼，要像只接得上上文的话（例如“密码就是：xxx”这种）。\n\n")

NEW_PROMPT = ("请写出 %d 条真实用户在一个桌面 AI 助手（中文 GUI 聊天框）里下达的完整工作订单。\n"
              "每条一行，不加编号，每条 10 到 40 个字，每条都是能独立成立的完整任务，不要出现“继续”“那个”“上面说的”这种接上文的话。\n"
              "场景要杂：服务器运维、文档处理、代码、数据分析、出行购物、写作、日程。\n"
              "参考风格（只参考风格，不要抄）：\n%s\n\n")

CHAT_PROMPT = ("请写出 %d 条真实用户在一个中文 AI 助手聊天框里说的闲聊话，不是工作订单，只是搭话或提问。\n"
               "每条一行，不加编号，每条 2 到 14 个字，像真人随手打的。\n"
               "例如：\n%s\n\n")


def main():
    fs = json.load(open(FEWSHOT, encoding="utf-8"))
    shots = fs["shots"]
    rows = []

    def add(text, action, task=""):
        t = (text or "").strip()
        if not t or len(t) < 2 or len(t) > 120:
            return
        rows.append({"text": t, "action": action, "task": task})

    # ---- 1. the running tasks -------------------------------------------
    anchor = "\n".join("- " + t for t in fs["real_tasks"][:18])
    job = chat(TASK_PROMPT % (NTASKS, anchor), max_tokens=1800, temperature=1.0)
    tasks = []
    for t in lines(job):
        if t not in tasks:
            tasks.append(t)
    tasks = tasks[:NTASKS]
    print("tasks:", len(tasks), file=sys.stderr)
    if not tasks:
        print("no tasks generated", file=sys.stderr)
        return 1

    # ---- 2. follow-ups bound to a task ----------------------------------
    def one_task(task):
        p = BOUND_PROMPT.format(task=task,
                                 sup="；".join(shots["supplement"][:3]),
                                 cor="；".join(shots["correction"][:3]),
                                 ctl="；".join(shots["control"][:3]),
                                 sta="现在到哪一步了")
        txt = chat(p, max_tokens=900, temperature=1.0)
        got = {}
        key = None
        for raw in (txt or "").splitlines():
            s = raw.strip()
            m = re.match(r"^\[(补充|更正|继续|进度)\]", s)
            if m:
                key = {"补充": "supplement", "更正": "correction", "继续": "control", "进度": "status"}[m.group(1)]
                s = s[m.end():].strip()
                if s:
                    got.setdefault(key, []).append(s)
                continue
            if key:
                for t in lines(s):
                    got.setdefault(key, []).append(t)
        out = []
        for k, v in got.items():
            for t in v[:6]:
                out.append((t, k, task))
        return out

    with concurrent.futures.ThreadPoolExecutor(max_workers=12) as ex:
        for res in ex.map(one_task, tasks):
            for t, k, task in res:
                add(t, k, task)
    print("bound done:", len(rows), file=sys.stderr)

    # ---- 3. standalone orders and chat lines -----------------------------
    def bulk(prompt, n, action):
        out = []
        with concurrent.futures.ThreadPoolExecutor(max_workers=6) as ex:
            futs = [ex.submit(chat, prompt, 900, 1.0) for _ in range(n)]
            for f in futs:
                out.extend(lines(f.result()))
        return out

    new_anchor = "\n".join("- " + t for t in shots["task"][:8])
    for t in bulk(NEW_PROMPT % (60, new_anchor), 8, "new"):
        add(t, "new")
    chat_anchor = "\n".join("- " + t for t in shots["smalltalk"][:2])
    for t in bulk(CHAT_PROMPT % (40, chat_anchor), 5, "chat"):
        add(t, "chat")

    seen = set()
    uniq = []
    for r in rows:
        k = (r["text"], r["action"])
        if k in seen:
            continue
        seen.add(k)
        uniq.append(r)
    os.makedirs(os.path.dirname(OUT), exist_ok=True)
    with open(OUT, "w", encoding="utf-8") as f:
        for r in uniq:
            f.write(json.dumps(r, ensure_ascii=False) + "\n")
    from collections import Counter
    print("wrote", len(uniq), OUT, file=sys.stderr)
    print(dict(Counter(r["action"] for r in uniq)), file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
