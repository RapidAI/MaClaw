import io
p = r"D:\workprj\aicoder\experiments\intent_decision\train_decision_head.py"
s = io.open(p, encoding="utf-8").read()

old = """        out.append({
            "utt": ins["utt"],
            "idx": ins["idx"],
            "u": u,
            "cands": cands,
            "ids": ids,
            "target": ids.index(target),
            "weight": float(ins.get("weight", 1.0)),
            "ambiguous": bool(ins.get("ambiguous")),
            "source": ins.get("source", "real"),
        })"""
new = """        action = ins.get("action", "")
        # The primary instance is the one whose state is the state the
        # person really was in: the bound task alone for a bound action,
        # nothing running for a new order or a chat line. Picking by
        # candidate count instead would silently pick the empty state and
        # turn every supplement into a new order.
        if action in ("supplement", "change", "control"):
            tid = target.split(":", 1)[1] if ":" in target else ""
            is_primary = bool(tid) and ins["state"] == [tid]
        else:
            is_primary = (not ins["state"]) and target == action
        out.append({
            "utt": ins["utt"],
            "idx": ins["idx"],
            "u": u,
            "cands": cands,
            "ids": ids,
            "target": ids.index(target),
            "weight": float(ins.get("weight", 1.0)),
            "ambiguous": bool(ins.get("ambiguous")),
            "source": ins.get("source", "real"),
            "action": action,
            "is_primary": is_primary,
        })"""
assert old in s, "build block not found"
s = s.replace(old, new)

old2 = """def pick_primary(items):
    """One instance per utterance: the shortest state, i.e. the real one."""
    prim = {}
    for d in items:
        cur = prim.get(d["utt"])
        if cur is None or len(d["cands"]) < len(cur["cands"]):
            prim[d["utt"]] = d
    return list(prim.values())"""
new2 = """def pick_primary(items):
    """One instance per utterance: the one whose state is the real one."""
    prim = {}
    for d in items:
        if not d.get("is_primary"):
            continue
        prim[d["utt"]] = d
    return list(prim.values())"""
assert old2 in s, "pick block not found"
s = s.replace(old2, new2)

io.open(p, "w", encoding="utf-8").write(s)
print("patched primary selection")
