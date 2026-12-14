"""Build the training set for the dynamic intake decision model.

Source of truth: reports/intent_head_eval_2026-12-13/intent_head_eval_191.csv
(191 real GUI utterances, 139 of them hand-labelled, 52 engine-injected).

The decision model is NOT a fixed classifier: the label depends on the state
running at the moment the message arrives. So every training instance is a
triple (utterance, state, target slot), and the same utterance appears with
several states and several targets.

Where the state comes from
-------------------------
Each row carries the session id, and a session id is the task slug plus a
stamp ("qing-li-xi-tong-1795052243997190500"). That slug is the task the
person was working on, so a supplement / correction / control utterance in
that session binds to it. That is real supervision for the pointer: the
target slot names the task it belongs to.

Stages
------
  python build_dataset.py texts     -> data/utt_texts.jsonl, data/task_texts.jsonl, data/seed.jsonl
  (run the Go dumper on both text files)
  python build_dataset.py instances -> data/instances.jsonl

The second stage needs the vectors because it picks hard negatives: a
distractor task is chosen to be as close as possible to the bound task (for
a bound action) or to the utterance (for a new order). "Weather again while
a weather task runs" is the case that separates a fixed classifier from a
decision model, and it only shows up if the distractors are near-duplicates.

Labels follow the runtime contract in corelib/agentservice/bot_intake.go:
  supplement / change with nothing to bind to -> "new"   (bot_intake.go:3218)
  a control word with nothing running         -> abstain (ask, do not guess)
  a new order stays a new order while other tasks run

Real rows only, except a handful of templated control/status/chat lines that
train the thin classes. Templates are marked "template" and never enter a
test split: a template in the test set would only measure memorisation.
"""

import argparse
import base64
import collections
import csv
import hashlib
import io
import json
import os
import random
import re
import struct
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
REPORT = os.path.join(ROOT, "reports", "intent_head_eval_2026-12-13", "intent_head_eval_191.csv")
DATA = os.path.join(ROOT, "experiments", "intent_decision", "data")

# gold class -> decision action
ACTION_OF_GOLD = {
    "task": "new",
    "smalltalk": "chat",
    "supplement": "supplement",
    "correction": "change",
    "control": "control",
}

# The control class mixes two runtime kinds: reading a task state and
# driving one. Only this row is a state query; the rest drive the run.
CONTROL_AS_STATUS = {
    "\uff08\u8ddf\u8fdb\u300c\u7ea2\u718a\u732b\u684c\u5ba0\u5305\u300d\u8fdb\u5ea6\uff09\u8bf7\u6c47\u62a5\u5f53\u524d\u8fdb\u5ea6",
}

# Templates: conventional phrasings the real corpus barely contains.
# They train the thin classes only, and never appear in a test split.
TEMPLATES = [
    ("chat", "\u4f60\u597d"),
    ("chat", "\u5728\u5417"),
    ("chat", "\u54c8\u55bd"),
    ("chat", "\u8c22\u8c22\u4f60"),
    ("chat", "\u82e6\u52e4\u4e86"),
    ("chat", "\u4f60\u662f\u8c01\u554a"),
    ("chat", "\u4eca\u5929\u5929\u6c14\u771f\u597d"),
    ("status", "\u73b0\u5728\u5230\u54ea\u4e00\u6b65\u4e86"),
    ("status", "\u8fdb\u5ea6\u600e\u4e48\u6837\u4e86"),
    ("status", "\u5f00\u59cb\u4e86\u5417"),
    ("status", "\u505a\u5b8c\u4e86\u5417"),
    ("status", "\u73b0\u5728\u600e\u4e48\u6837"),
    ("status", "\u62a5\u4e00\u4e0b\u5f53\u524d\u8fdb\u5c55"),
    ("control", "\u7ee7\u7eed"),
    ("control", "\u91cd\u8bd5"),
    ("control", "\u518d\u8bd5\u4e00\u6b21"),
    ("control", "\u63a5\u7740\u505a"),
    ("control", "\u6062\u590d"),
]

BOUND_ACTIONS = ("supplement", "change", "control")


def slug_of(session_id):
    """The task slug a session id carries, or "" when it carries none."""
    sid = (session_id or "").strip()
    if not sid or sid.startswith("file-companion:"):
        return ""
    sid = re.sub(r"-\d{10,}$", "", sid)
    return sid.strip()


def read_rows():
    with io.open(REPORT, encoding="utf-8-sig", newline="") as f:
        return list(csv.DictReader(f))


def task_id(text):
    return "t" + hashlib.sha1(text.encode("utf-8")).hexdigest()[:10]


def synth_task_id(text):
    return "x" + hashlib.sha1(text.encode("utf-8")).hexdigest()[:10]


SYNTH_ACTIONS = ("new", "supplement", "change", "control", "status", "chat")


def synth_action(raw):
    """The teacher writes "correction"; the decision model calls it "change".

    Without this alias the whole correction class of the teacher corpus is
    dropped silently - the corpus looks balanced, the instances do not.
    """
    a = (raw or "").strip()
    return {"correction": "change"}.get(a, a)


def write_jsonl(path, records):
    with io.open(path, "w", encoding="utf-8") as f:
        for r in records:
            f.write(json.dumps(r, ensure_ascii=False) + "\n")
    print("wrote", len(records), "->", os.path.relpath(path, ROOT))


def read_jsonl(path):
    out = []
    if not os.path.exists(path):
        return out
    with io.open(path, encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if line:
                out.append(json.loads(line))
    return out


def load_vectors(path):
    vecs = {}
    for rec in read_jsonl(path):
        buf = base64.b64decode(rec["vec"])
        vecs[rec["id"]] = list(struct.unpack("<%df" % (len(buf) // 4), buf))
    return vecs


def cos(a, b):
    s = 0.0
    for x, y in zip(a, b):
        s += x * y
    return s


def stage_texts():
    rows = read_rows()
    utts = {}
    tasks = {}
    seed = []
    stats = collections.Counter()
    # The most recent earlier user message of the same session: the turn
    # the current one continues. Production carries the same signal in
    # BotIntakeInput.Earlier, and it is what tells the model WHICH running
    # task a bare addition belongs to. Topical similarity cannot do it -
    # "the password is: ..." looks like nothing in particular.
    by_session = collections.defaultdict(list)
    for r in rows:
        if r["kind"] == "user" and (r["gold"] or "").strip():
            by_session[r["session_id"]].append(r)
    prev_by_idx = {}
    for sid, lst in by_session.items():
        lst.sort(key=lambda x: x["ts"])
        for i, r in enumerate(lst):
            if i > 0:
                # The utterance ids carry the "u" prefix (see uid below), so
                # the previous turn has to be stored the same way. Stored as
                # the bare index it never matched a text and the previous
                # turn of the real rows was never embedded - the signal the
                # runtime has (BotIntakeInput.Earlier) was simply absent.
                prev_by_idx[r["idx"]] = "u" + lst[i - 1]["idx"]
    # The title of the task a session runs. The session id carries a slug
    # of it, but the slug is a transliteration ("qing-li-xi-tong"), while
    # production carries the order itself in BotIntakeRun.Task. The title
    # used for training has to be the order text, or the state features
    # are computed against a different string than the runtime uses.
    opening_title = {}
    for r in rows:
        if r["kind"] != "user" or not (r["text"] or "").strip():
            continue
        sid = r["session_id"]
        cur = opening_title.get(sid)
        if cur is None or r["ts"] < cur[0]:
            opening_title[sid] = (r["ts"], r["text"].strip())
    for r in rows:
        kind = r["kind"]
        gold = (r["gold"] or "").strip()
        text = (r["text"] or "").strip()
        if kind != "user" or not gold or not text:
            stats["skipped"] += 1
            continue
        action = ACTION_OF_GOLD.get(gold)
        if action is None:
            stats["skipped_unknown_gold"] += 1
            continue
        if action == "control" and text in CONTROL_AS_STATUS:
            action = "status"
        uid = "u" + r["idx"]
        utts[uid] = text
        slug = slug_of(r["session_id"])
        bound = ""
        if slug:
            bound = task_id(slug)
            title = opening_title.get(r["session_id"], ("", ""))[1] or slug
            tasks[bound] = title
            # the first order of the session creates the task; every later
            # turn in it continues it
            opening = text == title
        else:
            stats["no_slug"] += 1
            opening = False
        seed.append({
            "utt": uid,
            "text": text,
            "gold": gold,
            "action": action,
            "bound": bound,
            "opening": opening,
            "session": r["session_id"],
            "ambiguous": r["ambiguous"] == "1",
            "idx": r["idx"],
            "prev": prev_by_idx.get(r["idx"], ""),
            # rows the ENGINE wrote (agent briefs, self-repair prompts) are
            # kept in the seed - their text is still the previous turn of
            # the row that follows, and their vector is still needed - but
            # they are not a thing a person typed, so they never become a
            # scored instance
            "illegal": r.get("illegal") == "1",
            "illegal_reason": r.get("illegal_reason") or "",
        })
        stats["gold_" + gold] += 1
    for j, (action, text) in enumerate(TEMPLATES):
        utts["T%03d" % j] = text
        seed.append({
            "utt": "T%03d" % j,
            "text": text,
            "gold": action,
            "action": action,
            "bound": "",
            "opening": False,
            "session": "",
            "ambiguous": False,
            "idx": "T%03d" % j,
        })

    # The teacher corpus: a balanced, state-aware seed set generated on the
    # DGX Spark. The real corpus holds ~180 distinct human utterances and
    # cannot train a probe that generalises; this can.
    synth = read_jsonl(os.path.join(DATA, "synth.jsonl"))
    stats["synth_rows"] = len(synth)
    for i, s in enumerate(synth):
        text = (s.get("text") or "").strip()
        action = synth_action(s.get("action"))
        task_text = (s.get("task") or "").strip()
        if not text or action not in SYNTH_ACTIONS:
            continue
        uid = "s%08d" % i
        utts[uid] = text
        if task_text:
            tasks[synth_task_id(task_text)] = task_text

    write_jsonl(os.path.join(DATA, "utt_texts.jsonl"),
                [{"id": k, "text": v} for k, v in sorted(utts.items())])
    write_jsonl(os.path.join(DATA, "task_texts.jsonl"),
                [{"id": k, "text": v} for k, v in sorted(tasks.items())])
    write_jsonl(os.path.join(DATA, "seed.jsonl"), seed)
    print("stats:", dict(stats))


def stage_instances():
    seed = read_jsonl(os.path.join(DATA, "seed.jsonl"))
    tasks = {r["id"]: r["text"] for r in read_jsonl(os.path.join(DATA, "task_texts.jsonl"))}
    uvec = load_vectors(os.path.join(DATA, "utt_vecs.jsonl"))
    tvec = load_vectors(os.path.join(DATA, "task_vecs.jsonl"))
    utts = {r["id"]: r["text"] for r in read_jsonl(os.path.join(DATA, "utt_texts.jsonl"))}
    if not uvec or not tvec:
        print("missing vectors: run the dumper on utt_texts/task_texts first")
        return 1
    rnd = random.Random(20261213)
    all_task_ids = sorted(tasks)

    def hard_neighbours(ref_vec, exclude, k=6):
        scored = []
        for tid in all_task_ids:
            if tid in exclude:
                continue
            v = tvec.get(tid)
            if v is None:
                continue
            scored.append((cos(ref_vec, v), tid))
        scored.sort(reverse=True)
        return [t for _, t in scored[:k]]

    instances = []
    for s in seed:
        if s.get("illegal"):
            continue
        u = uvec.get(s["utt"])
        if u is None:
            continue
        is_template = s["utt"].startswith("T")
        action = s["action"]
        bound = s["bound"]
        # The real rows are the distribution the head has to match, so they
        # weigh more than the synthetic ones.
        weight = 1.0 if s["ambiguous"] else 3.0
        base_state = [bound] if (bound and action in BOUND_ACTIONS) else []
        if bound and action in BOUND_ACTIONS:
            # A near-duplicate of the bound task is not a usable negative:
            # no model can tell "北京天气" from "重庆天气" when the utterance
            # is a bare addition. Those pairs are dropped, not labelled wrong.
            near = [t for t in hard_neighbours(tvec.get(bound, u), {bound})
                    if cos(tvec.get(bound, u), tvec.get(t, [0.0])) < 0.92]
        else:
            near = hard_neighbours(u, set())
        picks = []
        for tid in near:
            if tid != bound and tid not in picks:
                picks.append(tid)
            if len(picks) >= 2:
                break
        if is_template:
            # a template binds to whichever task is running
            anchor = picks[0] if picks else ""
            if action == "chat":
                pairs = [([], "chat")]
            elif action == "status":
                pairs = [([anchor], "status")] if anchor else []
            else:
                pairs = [([anchor], "%s:%s" % (action, anchor))] if anchor else []
        elif action == "chat":
            pairs = [([], "chat")]
        elif action == "new":
            pairs = [([], "new")]
        elif action == "status":
            pairs = [([], "status")]
        else:
            pairs = []
        if not is_template:
            if action == "chat":
                for p in picks[:2]:
                    pairs.append(([p], "chat"))
            elif action == "new":
                for p in picks[:2]:
                    pairs.append(([p], "new"))
                if base_state and not s["opening"]:
                    pairs.append((base_state, "new"))
            elif action == "status":
                for p in picks[:2]:
                    pairs.append(([p], "status"))
            else:
                if base_state:
                    pairs.append((base_state, "%s:%s" % (action, bound)))
                    for p in picks[:2]:
                        pairs.append((base_state + [p], "%s:%s" % (action, bound)))
                    # No "the same words, no task running -> new" instance.
                    # That is the runtime rule (bot_intake.go:3218), not the
                    # model`s job: the decision model says "supplement", and
                    # normalizeBotIntake turns it into a new order when
                    # there is no run to steer. Teaching it here instead
                    # makes the same utterance push "new" and "supplement"
                    # at once, and the action probe loses.
                else:
                    pairs.append(([], "undecided"))
        for pi, (state, target) in enumerate(pairs):
            # index 0 of the pair list is the state the person really was
            # in: the bound task alone, or nothing running.
            is_primary = 1 if (pi == 0 and target != "undecided") else 0
            instances.append({
                "utt": s["utt"],
                "text": s["text"],
                "state": list(state),
                "target": target,
                "action": action,
                "gold": s["gold"],
                "ambiguous": s["ambiguous"],
                "weight": weight,
                "source": "template" if is_template else "real",
                "idx": s["idx"],
                "prev": s.get("prev", ""),
                "primary": is_primary,
            })

    # ---- the teacher corpus ---------------------------------------------
    # Balanced and state-aware by construction: a bound utterance belongs
    # to the task it was written for, and a standalone order stays a new
    # order even while the last task is still running.
    synth = read_jsonl(os.path.join(DATA, "synth.jsonl"))
    synth_tasks = [t for t in all_task_ids if t.startswith("x")]

    # The teacher corpus, grouped by task. The previous user turn of a
    # continuation is the utterance before it in the same exchange, and
    # the first one continues the opening order (the task title itself).
    # That is the real turn structure: 71 of the 82 real new orders are
    # the first message of their session, and the continuations come
    # after it.
    by_task = collections.OrderedDict()
    synth_rows = []
    for i, s in enumerate(synth):
        text = (s.get("text") or "").strip()
        action = synth_action(s.get("action"))
        task_text = (s.get("task") or "").strip()
        if not text or action not in SYNTH_ACTIONS:
            continue
        uid = "s%08d" % i
        if uid not in uvec:
            continue
        bound = synth_task_id(task_text) if task_text else ""
        synth_rows.append((uid, action, task_text, bound,
                           float(s.get("weight", 1.0)), int(s.get("patch", 0))))
        if bound:
            by_task.setdefault(bound, []).append(uid)
    prev_of = {}
    for bound, uids in by_task.items():
        for j, uid in enumerate(uids):
            prev_of[uid] = uids[j - 1] if j > 0 else ""
    prev_texts = {}

    # The twin of a task does not depend on the row, only on the
    # task. With 23k rows and 655 tasks, recomputing it per row means
    # 16 million cosines over 1024 dimensions - half an hour of pure
    # python. The answer is the same for every row of a task, so it is
    # computed once.
    twin_cache = {}

    def synth_twins(bound, k=1):
        """The closest tasks to the bound one that are NOT near-duplicates.

        A near-duplicate (>0.92 cosine) is unlearnable label noise; a
        random task is too easy. The twin has to be topically close enough
        for the pointer to be a real decision.
        """
        if bound in twin_cache:
            return twin_cache[bound]
        bv = tvec.get(bound)
        if bv is None:
            twin_cache[bound] = []
            return []
        scored = []
        for tid in synth_tasks:
            if tid == bound:
                continue
            v = tvec.get(tid)
            if v is None:
                continue
            c = cos(bv, v)
            if c >= 0.92:
                continue
            scored.append((c, tid))
        scored.sort(reverse=True)
        out = [t for _, t in scored[:k]]
        twin_cache[bound] = out
        return out
    for uid, action, task_text, bound, sweight, spatch in synth_rows:
        text = utts.get(uid, "")
        pairs = []
        prev = prev_of.get(uid, "")
        prev_task = ""
        if action in BOUND_ACTIONS and bound:
            pairs.append(([bound], "%s:%s" % (action, bound)))
            if prev:
                prev_task = ""
            else:
                # the first continuation of the task continues the order
                # that opened it
                prev_task = bound
            # the same words with a near twin running: the binding must hold
            for p in synth_twins(bound):
                pairs.append(([bound, p], "%s:%s" % (action, bound)))
        elif action == "new":
            pairs.append(([], "new"))
            # a new order usually opens a session: no previous turn. The
            # rest arrives in the middle of one.
            if synth_tasks and rnd.random() < 0.4:
                t = rnd.choice(synth_tasks)
                pairs.append(([t], "new"))
                prev_task = t
        elif action == "chat":
            pairs.append(([], "chat"))
            if synth_tasks and rnd.random() < 0.4:
                t = rnd.choice(synth_tasks)
                pairs.append(([t], "chat"))
                prev_task = t
        elif action == "status":
            pairs.append(([], "status"))
            if synth_tasks:
                t = rnd.choice(synth_tasks)
                pairs.append(([t], "status"))
        if prev:
            prev_texts[prev] = utts.get(prev, "")
        for pi, (state, target) in enumerate(pairs):
            instances.append({
                "utt": uid,
                "text": text,
                "state": list(state),
                "target": target,
                "action": action,
                "gold": action,
                "ambiguous": False,
                "weight": sweight,
                "patch": spatch,
                "source": "synthetic",
                "idx": uid,
                "prev": prev,
                "prev_task": prev_task,
                "primary": 1 if pi == 0 else 0,
            })

    write_jsonl(os.path.join(DATA, "instances.jsonl"), instances)
    print("actions:", dict(collections.Counter(i["action"] for i in instances)))
    print("targets:", dict(collections.Counter(i["target"].split(":")[0] for i in instances)))
    return 0


def stage_prev():
    """The utterances that are read as the previous turn.

    Only these need the role-none vector: the probe reads the utterance
    with the classification role, while the previous turn is compared
    with the task vectors and therefore has to live in the role-none
    space the task vectors live in.
    """
    utts = {r["id"]: r["text"] for r in read_jsonl(os.path.join(DATA, "utt_texts.jsonl"))}
    need = {}
    for ins in read_jsonl(os.path.join(DATA, "instances.jsonl")):
        pv = ins.get("prev") or ""
        if pv and pv in utts:
            need[pv] = utts[pv]
    write_jsonl(os.path.join(DATA, "prev_texts.jsonl"),
                [{"id": k, "text": v} for k, v in sorted(need.items())])


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    ap.add_argument("stage", choices=["texts", "instances", "prev"])
    # The dataset directory can be pointed elsewhere. The expanded
    # evaluation set lives in its own directory, and the head that ships
    # is trained on the production vectors of THIS machine - the screening
    # runs on the dgx use the vectors of the dgx.
    ap.add_argument("--report", default=REPORT,
                    help="the evaluation CSV the gold labels come from")
    ap.add_argument("--data", default=DATA,
                    help="the dataset directory (default: the data "
                         "directory of this checkout)")
    args = ap.parse_args()
    globals()["DATA"] = args.data
    globals()["REPORT"] = args.report
    os.makedirs(args.data, exist_ok=True)
    if args.stage == "texts":
        stage_texts()
    elif args.stage == "prev":
        stage_prev()
    else:
        sys.exit(stage_instances())
