# -*- coding: utf-8 -*-
"""Is the recorded 0.770 reachable in the production vector space?

The recorded fixed linear head (intent_head.pt) was trained on the Mac mini
with the full-precision encoder: "Instruct: {task}\nQuery:{text}", last-token
pooling, L2 norm, 1024 dims, a Dropout + Linear layer, class-weighted CE,
AdamW. Its 0.770 lives in THAT space.

This script replicates the same recipe - same corpora, same optimiser, same
early stopping - on the production GGUF vectors, and scores it on the same
139 real rows. The number it prints is the honest baseline the decision
model has to beat, measured in the space the decision model runs in.
"""

import argparse
import base64
import collections
import io
import json
import os
import struct
import sys

import torch
import torch.nn as nn

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(os.path.dirname(HERE)))
DATA = os.path.join(ROOT, "experiments", "intent_decision", "data")

LABELS = ["smalltalk", "task", "supplement", "correction", "control"]
ACTION_OF_LABEL = {
    "smalltalk": "chat",
    "task": "new",
    "supplement": "supplement",
    "correction": "change",
    "control": "control",
}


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
    out = {}
    for rec in read_jsonl(path):
        buf = base64.b64decode(rec["vec"])
        out[rec["id"]] = torch.tensor(struct.unpack("<%df" % (len(buf) // 4), buf), dtype=torch.float32)
    return out


def score(y_true, y_pred):
    per = {}
    f1s = []
    correct = 0
    for lab in LABELS:
        tp = sum(1 for t, p in zip(y_true, y_pred) if t == lab and p == lab)
        fp = sum(1 for t, p in zip(y_true, y_pred) if t != lab and p == lab)
        fn = sum(1 for t, p in zip(y_true, y_pred) if t == lab and p != lab)
        prec = tp / (tp + fp) if (tp + fp) else 0.0
        rec = tp / (tp + fn) if (tp + fn) else 0.0
        f1 = 2 * prec * rec / (prec + rec) if (prec + rec) else 0.0
        per[lab] = {"precision": round(prec, 3), "recall": round(rec, 3), "f1": round(f1, 3), "support": tp + fn}
        if tp + fn:
            f1s.append(f1)
        correct += tp
    return {
        "accuracy": correct / len(y_true) if y_true else 0.0,
        "macro_f1": sum(f1s) / len(f1s) if f1s else 0.0,
        "per_class": per,
    }


class Head(nn.Module):
    def __init__(self, dim, n, drop):
        super().__init__()
        self.drop = nn.Dropout(drop)
        self.fc = nn.Linear(dim, n)

    def forward(self, x):
        return self.fc(self.drop(x))


def fit(x, y, epochs, lr, drop, seed, patience):
    torch.manual_seed(seed)
    counts = torch.bincount(y, minlength=len(LABELS)).float().clamp(min=1)
    weight = counts.sum() / (len(LABELS) * counts)
    head = Head(x.shape[1], len(LABELS), drop)
    opt = torch.optim.AdamW(head.parameters(), lr=lr, weight_decay=1e-2)
    loss_fn = nn.CrossEntropyLoss(weight=weight)
    n = len(y)
    rng = torch.Generator().manual_seed(seed)
    perm = torch.randperm(n, generator=rng)
    n_es = max(len(LABELS), int(round(n * 0.15)))
    es_idx, fit_idx = perm[:n_es], perm[n_es:]
    best_state, best_f1, best_epoch, stale = None, -1.0, 0, 0
    for epoch in range(1, epochs + 1):
        head.train()
        for i in range(0, len(fit_idx), 32):
            xb, yb = x[fit_idx[i:i + 32]], y[fit_idx[i:i + 32]]
            opt.zero_grad()
            loss = loss_fn(head(xb), yb)
            loss.backward()
            opt.step()
        head.eval()
        with torch.no_grad():
            pred = [LABELS[i] for i in head(x[es_idx]).argmax(dim=1).tolist()]
            gold = [LABELS[i] for i in y[es_idx].tolist()]
            f1 = score(gold, pred)["macro_f1"]
        if f1 > best_f1 + 1e-4:
            best_f1, best_epoch, stale = f1, epoch, 0
            best_state = {k: v.detach().cpu().clone() for k, v in head.state_dict().items()}
        else:
            stale += 1
            if stale >= patience:
                break
    head.load_state_dict(best_state)
    head.eval()
    return head, {"best_epoch": best_epoch, "es_macro_f1": round(best_f1, 4)}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--epochs", type=int, default=200)
    ap.add_argument("--lr", type=float, default=1e-2)
    ap.add_argument("--dropout", type=float, default=0.1)
    ap.add_argument("--seed", type=int, default=7)
    ap.add_argument("--patience", type=int, default=40)
    args = ap.parse_args()
    torch.manual_seed(args.seed)

    fixed = read_jsonl(os.path.join(DATA, "fixed_texts.jsonl"))
    fvec = load_vectors(os.path.join(DATA, "fixed_vecs.jsonl"))
    X, Y = [], []
    for r in fixed:
        v = fvec.get(r["id"])
        if v is None:
            continue
        X.append(v)
        Y.append(LABELS.index(r["label"]))
    X = torch.stack(X)
    Y = torch.tensor(Y, dtype=torch.long)
    print("train rows:", len(X), dict(collections.Counter(LABELS[i] for i in Y.tolist())))

    # the real rows: the same 139 the recorded report scores
    uvec = load_vectors(os.path.join(DATA, "utt_vecs.jsonl"))
    seed = read_jsonl(os.path.join(DATA, "seed.jsonl"))
    real = []
    for s in seed:
        if s["source"] if "source" in s else False:
            continue
        v = uvec.get(s["utt"])
        if v is None:
            continue
        if s["utt"].startswith("T"):
            continue
        real.append((v, s["gold"], bool(s.get("ambiguous"))))
    print("real rows:", len(real))
    XR = torch.stack([r[0] for r in real])
    YR = [r[1] for r in real]

    head, info = fit(X, Y, args.epochs, args.lr, args.dropout, args.seed, args.patience)
    with torch.no_grad():
        pred = [LABELS[i] for i in head(XR).argmax(dim=1).tolist()]
    full = score(YR, pred)
    clear = score([g for g, a, amb in zip(YR, pred, [r[2] for r in real]) if not a],
                  [p for p, a in zip(pred, [r[2] for r in real]) if not a])
    print(json.dumps({"fit": info, "real139": full, "real_clear115": clear}, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
