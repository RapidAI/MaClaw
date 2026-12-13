import io, re, sys
p = r"D:\workprj\aicoder\experiments\intent_decision\train_decision_head.py"
s = io.open(p, encoding="utf-8").read()

# 1. fix the mangled feature-count line
s = re.sub(r'^\s*"feature":.*$', '        "feature": NFEAT,', s, flags=re.M)

# 2. replace the eval block: fair ablation + linear-head control
old = """        # state ablation: same weights, no task slots in the slice
        no_state = [d for d in primary]
        abl_pred = []
        for d in no_state:
            cands = [(a, t) for a, t in d["cands"] if not t]
            ids = [c[0] + (":" + c[1] if c[1] else "") for c in cands]
            with torch.no_grad():
                lg = model.score(d["u"], cands, tvec, use_state=False)
            p = torch.softmax(lg / temp, dim=0)
            slot = ids[int(p.argmax())]
            gold = d["ids"][d["target"]]
            abl_pred.append(1 if slot == gold else 0)
        abl_acc = sum(abl_pred) / max(1, len(primary))
        # action-level accuracy (collapse status into control)
        act_pred = [action_of_slot(primary[i]["ids"][p]) for i, p in enumerate(pred)]
        act_gold = [action_of_slot(primary[i]["ids"][y]) for i, y in enumerate(labels_t)]
        act_acc = sum(1 for a, b in zip(act_pred, act_gold) if a == b) / max(1, len(primary))
"""
new = """        # action-level accuracy: the slot decides WHICH task, the action
        # decides WHAT to do. A fixed classifier can only get the action.
        act_pred = [common(action_of_slot(primary[i]["ids"][p])) for i, p in enumerate(pred)]
        act_gold = [common(action_of_slot(primary[i]["ids"][y])) for i, y in enumerate(labels_t)]
        act_acc = sum(1 for a, b in zip(act_pred, act_gold) if a == b) / max(1, len(primary))
        # state ablation: the SAME weights on a task-free candidate slice.
        # That is a fixed classifier, and it is the control this model has
        # to beat. Task-free slots exist for every action, so the ablated
        # model can still answer "supplement" - it just cannot say which
        # task it belongs to.
        ABL_CANDS = [(a, "") for a in ACTIONS] + [(ABSTAIN, "")]
        abl_ok = 0
        for i, d in enumerate(primary):
            with torch.no_grad():
                lg = model.score(d["u"], ABL_CANDS, tvec, use_state=False)
            pa = torch.softmax(lg / temp, dim=0)
            abl_action = common(ABL_CANDS[int(pa.argmax())][0])
            if abl_action == act_gold[i]:
                abl_ok += 1
        abl_acc = abl_ok / max(1, len(primary))
        # the recorded linear head, on the same rows, as an external control
        lin_ok = 0
        lin_n = 0
        for i, d in enumerate(primary):
            lab = LINEAR_PRED.get(str(d["idx"]))
            if lab is None:
                continue
            lin_n += 1
            if lab == act_gold[i]:
                lin_ok += 1
        lin_acc = (lin_ok / lin_n) if lin_n else 0.0
"""
assert old in s, "eval block not found"
s = s.replace(old, new)

# 3. add the common action space + the linear head predictions
anchor = """def action_of_slot(slot):
    return slot.split(":")[0]
"""
add = """def action_of_slot(slot):
    return slot.split(":")[0]


# The comparison space for the external control: the recorded linear head
# has no "status" class, so a state query counts as a control word.
COMMON = {"status": "control"}
LINEAR_LABEL = {
    "task": "new",
    "smalltalk": "chat",
    "supplement": "supplement",
    "correction": "change",
    "control": "control",
}


def common(a):
    return COMMON.get(a, a)


def load_linear_predictions():
    path = os.path.join(ROOT, "reports", "intent_head_eval_2026-12-13", "intent_head_eval_191.csv")
    out = {}
    if not os.path.exists(path):
        return out
    import csv
    with io.open(path, encoding="utf-8-sig", newline="") as f:
        for row in csv.DictReader(f):
            lab = (row.get("linear_label") or "").strip()
            if lab in LINEAR_LABEL:
                out[row["idx"]] = LINEAR_LABEL[lab]
    return out


LINEAR_PRED = load_linear_predictions()
"""
assert anchor in s
s = s.replace(anchor, add)

# 4. report the linear head in the fold summary
old2 = '            "ablated_acc": abl_acc,'
new2 = '            "ablated_acc": abl_acc,\n            "linear_acc": lin_acc,'
assert old2 in s
s = s.replace(old2, new2)

old3 = '        "mean_ablated_acc": mean("ablated_acc"),'
new3 = '        "mean_ablated_acc": mean("ablated_acc"),\n        "mean_linear_acc": mean("linear_acc"),'
assert old3 in s
s = s.replace(old3, new3)

old4 = """        print("fold", f, "n=%d slot=%.3f act=%.3f ablated=%.3f T=%.2f ece=%.3f" % (
            len(primary), slot_acc, act_acc, abl_acc, temp, ece(probs_t, labels_t)))"""
new4 = """        print("fold", f, "n=%d slot=%.3f act=%.3f ablated=%.3f linear=%.3f T=%.2f ece=%.3f" % (
            len(primary), slot_acc, act_acc, abl_acc, lin_acc, temp, ece(probs_t, labels_t)))"""
assert old4 in s
s = s.replace(old4, new4)

io.open(p, "w", encoding="utf-8").write(s)
print("patched")
