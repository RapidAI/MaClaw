# -*- coding: utf-8 -*-
"""Port the Mac mini corpus into the production vector space.

The recorded fixed linear head (intent_head.pt) was trained on the Mac mini
with the full-precision encoder, on a seed set of 487 hand-written Chinese
utterances plus web dialogue rows. Its numbers live in that space. This
script copies the corpora into the production space so the same recipe can
be measured here - which is the only honest way to say whether the decision
model beats the fixed head.
"""

import io
import json
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(os.path.dirname(HERE)))
DATA = os.path.join(ROOT, "experiments", "intent_decision", "data")
MAC = os.path.join(HERE, "macmini")

# gold label -> decision action
LABEL_OF_ACTION = {
    "smalltalk": "chat",
    "task": "new",
    "supplement": "supplement",
    "correction": "change",
    "control": "control",
}
ACTION_OF_LABEL = {v: k for k, v in LABEL_OF_ACTION.items()}

SOURCES = [("seed.jsonl", "seed5"), ("web.jsonl", "web"), ("web_v2.jsonl", "webv2")]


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


def main():
    rows = []
    seen = set()
    for fn, src in SOURCES:
        for r in read_jsonl(os.path.join(MAC, fn)):
            text = (r.get("text") or "").strip()
            lab = (r.get("label") or "").strip()
            if not text or lab not in LABEL_OF_ACTION:
                continue
            if text in seen:
                continue
            seen.add(text)
            rows.append({
                "id": "%s-%05d" % (src, len(rows)),
                "text": text,
                "label": lab,
                "action": LABEL_OF_ACTION[lab],
                "source": src,
                "lang": r.get("lang", ""),
            })
    out = os.path.join(DATA, "fixed_texts.jsonl")
    with io.open(out, "w", encoding="utf-8") as f:
        for r in rows:
            f.write(json.dumps(r, ensure_ascii=False) + "\n")
    import collections
    print("wrote", len(rows), "->", out)
    print("by label:", dict(collections.Counter(r["label"] for r in rows)))
    print("by source:", dict(collections.Counter(r["source"] for r in rows)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
