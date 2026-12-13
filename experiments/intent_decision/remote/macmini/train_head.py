#!/usr/bin/env python3
"""Frozen Qwen3-Embedding-0.6B, train a linear head only.

The encoder is eval() and requires_grad False. Embeddings are cached, then
only the head is optimized. Encoder SHA-256 must match before and after.
Official pooling is last-token, then L2 norm. MRL truncation keeps the first
N dimensions and re-normalizes; the encoder weights are not touched.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import random
from collections import Counter, defaultdict
from pathlib import Path

import torch
import torch.nn as nn
from torch.utils.data import DataLoader, TensorDataset

LABELS = ["smalltalk", "task", "supplement", "correction", "control"]
TASK = (
    "Classify a user utterance in an assistant GUI as smalltalk, a new task, "
    "a supplement to the current task, a correction of the current task, or a control command."
)


def read_jsonl(path):
    return [json.loads(l) for l in Path(path).read_text(encoding="utf-8").splitlines() if l.strip()]


def instruct(text):
    # Official Qwen3-Embedding format: no space after "Query:".
    return f"Instruct: {TASK}\nQuery:{text}"


def last_token_pool(hidden, mask):
    if mask[:, -1].sum() == mask.shape[0]:
        return hidden[:, -1]
    idx = torch.arange(hidden.shape[0], device=hidden.device)
    return hidden[idx, mask.sum(dim=1) - 1]


def digest(model):
    h = hashlib.sha256()
    for name, p in model.named_parameters():
        h.update(name.encode())
        h.update(p.detach().cpu().contiguous().numpy().tobytes())
    return h.hexdigest()


def device_of(prefer="auto"):
    # torch 2.8 on this Mac mini returns NaN for Qwen3 on MPS. CPU is correct.
    # A future MPS build can opt in with --device mps after a finite-value probe.
    if prefer == "cpu":
        return torch.device("cpu")
    if prefer == "mps":
        return torch.device("mps")
    if prefer == "cuda":
        return torch.device("cuda")
    if torch.cuda.is_available():
        return torch.device("cuda")
    return torch.device("cpu")


def load_encoder(path, device):
    from transformers import AutoModel, AutoTokenizer
    tok = AutoTokenizer.from_pretrained(path, padding_side="left", trust_remote_code=True)
    model = AutoModel.from_pretrained(path, trust_remote_code=True, torch_dtype=torch.float32).to(device).eval()
    n = 0
    for p in model.parameters():
        p.requires_grad = False
        n += p.numel()
    if any(p.requires_grad for p in model.parameters()):
        raise RuntimeError("encoder still trainable")
    return tok, model, n


@torch.no_grad()
def encode(texts, tok, model, device, bs, max_length, dim):
    out = []
    for i in range(0, len(texts), bs):
        batch = [instruct(t) for t in texts[i:i + bs]]
        tokens = tok(batch, padding=True, truncation=True, max_length=max_length, return_tensors="pt")
        tokens = {k: v.to(device) for k, v in tokens.items()}
        hidden = model(**tokens).last_hidden_state
        vec = last_token_pool(hidden, tokens["attention_mask"]).float()
        if not torch.isfinite(vec).all():
            raise RuntimeError(f"non-finite embedding on {device} at batch {i}; refusing to train on NaN")
        if dim and dim < vec.shape[1]:
            vec = vec[:, :dim]
        vec = torch.nn.functional.normalize(vec, p=2, dim=1)
        out.append(vec.cpu())
    return torch.cat(out, dim=0)


def split_rows(rows, ratio, seed):
    by = defaultdict(list)
    for r in rows:
        by[r["label"]].append(r)
    rng = random.Random(seed)
    train, val = [], []
    for items in by.values():
        items = items[:]
        rng.shuffle(items)
        n_val = max(1, int(round(len(items) * ratio)))
        if n_val >= len(items):
            n_val = max(1, len(items) // 5)
        val.extend(items[:n_val])
        train.extend(items[n_val:])
    rng.shuffle(train)
    rng.shuffle(val)
    return train, val


def score(y_true, y_pred):
    per, f1s, correct = {}, [], 0
    for lab in LABELS:
        tp = sum(t == lab and p == lab for t, p in zip(y_true, y_pred))
        fp = sum(t != lab and p == lab for t, p in zip(y_true, y_pred))
        fn = sum(t == lab and p != lab for t, p in zip(y_true, y_pred))
        prec = tp / (tp + fp) if tp + fp else 0.0
        rec = tp / (tp + fn) if tp + fn else 0.0
        f1 = 2 * prec * rec / (prec + rec) if prec + rec else 0.0
        support = sum(t == lab for t in y_true)
        per[lab] = {"precision": prec, "recall": rec, "f1": f1, "support": support}
        if support:
            f1s.append(f1)
        correct += tp
    return {
        "accuracy": correct / len(y_true) if y_true else 0.0,
        "macro_f1": sum(f1s) / len(f1s) if f1s else 0.0,
        "per_class": per,
    }


def keyword_predict(text):
    t = text.lower()
    corr = ["不是", "改成", "写错", "更正", "不对", "别用", "不要用", "wrong", "change it", "replace"]
    supp = ["另外", "补充", "还有", "顺便", "再加", "记得", "also ", "add a", "include "]
    ctrl = ["继续", "停止", "取消", "暂停", "进度", "先停", "先别", "别做了", "做到哪", "status", "cancel", "pause", "resume", "hold on", "stop"]
    task = ["帮我", "做一个", "训练", "写一个", "生成", "部署", "新建", "请实现", "请把", "build", "train ", "start a", "make a", "fix "]
    if any(k in t for k in corr):
        return "correction"
    if any(k in t for k in supp):
        return "supplement"
    if any(k in t for k in ctrl):
        return "control"
    if any(k in t for k in task):
        return "task"
    return "smalltalk"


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
    # Hold out 15% of the train vectors for early stopping so val stays untouched.
    rng = torch.Generator().manual_seed(seed)
    perm = torch.randperm(n, generator=rng)
    n_es = max(len(LABELS), int(round(n * 0.15)))
    es_idx, fit_idx = perm[:n_es], perm[n_es:]
    loader = DataLoader(TensorDataset(x[fit_idx], y[fit_idx]), batch_size=32, shuffle=True)
    best_state, best_f1, best_epoch, stale, last = None, -1.0, 0, 0, None
    for epoch in range(1, epochs + 1):
        head.train()
        total, seen = 0.0, 0
        for xb, yb in loader:
            opt.zero_grad()
            loss = loss_fn(head(xb), yb)
            loss.backward()
            opt.step()
            total += float(loss) * len(yb)
            seen += len(yb)
        last = total / max(seen, 1)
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
    return head, last, {"best_epoch": best_epoch, "es_macro_f1": best_f1, "fit_n": int(len(fit_idx)), "es_n": int(n_es)}


@torch.no_grad()
def predict(head, x):
    return [LABELS[i] for i in head(x).argmax(dim=1).tolist()]


def errors(rows, pred):
    return [
        {"id": r["id"], "gold": r["label"], "pred": p, "text": r["text"]}
        for r, p in zip(rows, pred) if r["label"] != p
    ]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", required=True)
    ap.add_argument("--epochs", type=int, default=200)
    ap.add_argument("--lr", type=float, default=1e-2)
    ap.add_argument("--dropout", type=float, default=0.1)
    ap.add_argument("--val-ratio", type=float, default=0.2)
    ap.add_argument("--seed", type=int, default=7)
    ap.add_argument("--batch-size", type=int, default=8)
    ap.add_argument("--max-length", type=int, default=128)
    ap.add_argument("--dim", type=int, default=256, help="MRL truncation; 0 keeps 1024")
    ap.add_argument("--patience", type=int, default=40)
    ap.add_argument("--device", default="cpu", choices=["auto", "cpu", "mps", "cuda"])
    ap.add_argument("--extra", default="", help="optional extra train jsonl; never mixed into hard/probe")
    args = ap.parse_args()
    root = Path(__file__).resolve().parent
    seed_rows = read_jsonl(root / "data/seed.jsonl")
    hard_rows = read_jsonl(root / "data/hard.jsonl")
    probe_path = root / "data/probe.jsonl"
    probe_rows = read_jsonl(probe_path) if probe_path.exists() else []
    extra_rows = []
    if args.extra:
        extra_path = Path(args.extra)
        if not extra_path.is_absolute():
            extra_path = root / extra_path
        extra_rows = read_jsonl(extra_path)
    bad = {r["label"] for r in seed_rows + hard_rows + probe_rows + extra_rows} - set(LABELS)
    if bad:
        raise SystemExit(f"unknown labels: {sorted(bad)}")
    held_text = {r["text"] for r in hard_rows + probe_rows}
    seed_text = {s["text"] for s in seed_rows}
    leaked = [r["id"] for r in hard_rows + probe_rows if r["text"] in seed_text]
    if leaked:
        raise SystemExit(f"held-out text leaks into seed: {leaked}")
    extra_leak = [r.get("id") for r in extra_rows if r["text"] in held_text or r["text"] in seed_text]
    if extra_leak:
        raise SystemExit(f"extra overlaps seed or held-out: {extra_leak[:8]}")
    cross = {r["text"] for r in hard_rows} & {r["text"] for r in probe_rows}
    if cross:
        raise SystemExit(f"probe overlaps hard: {sorted(cross)}")
    # Extra web rows train only. Val stays a slice of the original seed so the
    # before/after number is comparable. Hard and probe stay untouched.
    train_rows, val_rows = split_rows(seed_rows, args.val_ratio, args.seed)
    train_rows = train_rows + extra_rows
    device = device_of(args.device)
    tok, model, frozen = load_encoder(args.model, device)
    before = digest(model)
    groups = {"train": train_rows, "val": val_rows, "hard": hard_rows}
    if probe_rows:
        groups["probe"] = probe_rows
    vecs = {}
    for name, rows in groups.items():
        vecs[name] = encode([r["text"] for r in rows], tok, model, device, args.batch_size, args.max_length, args.dim)
    after = digest(model)
    if before != after:
        raise SystemExit("encoder weights changed while embedding")
    y = torch.tensor([LABELS.index(r["label"]) for r in train_rows])
    head, loss, fit_info = fit(vecs["train"], y, args.epochs, args.lr, args.dropout, args.seed, args.patience)
    if digest(model) != before or any(p.requires_grad for p in model.parameters()):
        raise SystemExit("encoder was not left frozen")
    report = {
        "model": args.model,
        "device": str(device),
        "frozen_params": frozen,
        "encoder_sha256": before,
        "encoder_unchanged": True,
        "trainable": "dropout + linear head only",
        "pooling": "last_token_l2",
        "embed_dim": int(vecs["train"].shape[1]),
        "mrl_dim": args.dim,
        "head_params": sum(p.numel() for p in head.parameters()),
        "train_loss": loss,
        "fit": fit_info,
        "n_train": len(train_rows),
        "n_extra": len(extra_rows),
        "n_val": len(val_rows),
        "n_hard": len(hard_rows),
        "n_probe": len(probe_rows),
        "label_counts_seed": dict(Counter(r["label"] for r in seed_rows)),
        "splits": {},
        "baseline": {},
        "errors": {},
    }
    for name, rows in groups.items():
        gold = [r["label"] for r in rows]
        pred = predict(head, vecs[name])
        report["splits"][name] = score(gold, pred)
        report["baseline"][name] = score(gold, [keyword_predict(r["text"]) for r in rows])
        if name != "train":
            report["errors"][name] = errors(rows, pred)
    val_f1 = report["splits"]["val"]["macro_f1"]
    hard_f1 = report["splits"]["hard"]["macro_f1"]
    base_val = report["baseline"]["val"]["macro_f1"]
    base_hard = report["baseline"]["hard"]["macro_f1"]
    probe_f1 = report["splits"].get("probe", {}).get("macro_f1")
    base_probe = report["baseline"].get("probe", {}).get("macro_f1")
    notes = [
        "Seed texts are hand-written, not real GUI logs. This is a smoke test, not a launch score.",
        "hard.jsonl was not used to fit the head or to pick the epoch.",
        "Early stopping used a slice of the training vectors, not the validation split.",
    ]
    if report["splits"]["train"]["macro_f1"] - val_f1 > 0.15:
        notes.append("Train/val gap > 0.15: the head may be memorizing the seed.")
    if val_f1 >= 0.99 and len(val_rows) < 80:
        notes.append("Val is nearly perfect on a small split. Do not treat it as generalization.")
    if hard_f1 + 0.05 < val_f1:
        notes.append("Hard set is weaker than val.")
    if val_f1 < base_val or hard_f1 < base_hard or (probe_f1 is not None and probe_f1 < base_probe):
        notes.append("Head lost to the keyword baseline on at least one split. Do not ship it.")
    if probe_f1 is not None and abs(probe_f1 - hard_f1) > 0.08:
        notes.append("Probe and hard disagree by more than 0.08. The held-out number is not stable.")
    if val_f1 - base_val < 0.03:
        notes.append("Gain over the keyword baseline on val is under 0.03.")
    target = 0.85
    probe_ok = probe_f1 is None or (probe_f1 >= target and probe_f1 >= base_probe)
    met = val_f1 >= target and hard_f1 >= target and probe_ok and val_f1 >= base_val and hard_f1 >= base_hard
    report["target_macro_f1"] = target
    report["target_met"] = bool(met)
    report["credibility"] = notes
    report["comparison"] = {
        "val_head_macro_f1": val_f1,
        "val_baseline_macro_f1": base_val,
        "val_gain": val_f1 - base_val,
        "hard_head_macro_f1": hard_f1,
        "hard_baseline_macro_f1": base_hard,
        "hard_gain": hard_f1 - base_hard,
        "probe_head_macro_f1": probe_f1,
        "probe_baseline_macro_f1": base_probe,
        "probe_gain": None if probe_f1 is None else probe_f1 - base_probe,
    }
    art = root / "artifacts"
    art.mkdir(exist_ok=True)
    torch.save({
        "labels": LABELS,
        "dim": int(vecs["train"].shape[1]),
        "state_dict": {k: v.cpu() for k, v in head.state_dict().items()},
        "model": args.model,
        "encoder_sha256": before,
        "instruct": TASK,
        "instruct_format": "Instruct: {task}\\nQuery:{text}",
        "pooling": "last_token_l2",
        "mrl_dim": args.dim,
    }, art / "intent_head.pt")
    (art / "metrics.json").write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
    print(json.dumps({
        "encoder_unchanged": True,
        "embed_dim": report["embed_dim"],
        "fit": fit_info,
        "comparison": report["comparison"],
        "target_met": met,
        "val_errors": len(report["errors"]["val"]),
        "hard_errors": report["errors"]["hard"],
        "probe_errors": report["errors"].get("probe", []),
        "credibility": notes,
    }, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
