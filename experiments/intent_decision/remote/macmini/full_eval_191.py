#!/usr/bin/env python3
"""Full-set evaluation of the trained five-class intent heads on real GUI utterances.

Runs the frozen Qwen3-Embedding-0.6B encoder ONCE and scores every utterance with
both trained heads:
  * linear head  -> artifacts/intent_head.pt      (artifacts/metrics.json)
  * pointer head -> artifacts/openjev_head.pt     (artifacts/openjev_metrics.json)
Both heads share the same encoder, pooling and instruct format, so one embedding
pass serves both. No gold labels exist for this set: the script reports
distributions, confidence and cross-head disagreement, never an accuracy.
"""
import argparse
import importlib.util
import json
import os
import time
from pathlib import Path

import torch
import torch.nn as nn
import torch.nn.functional as F

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("ojh", HERE / "openjev_head.py")
ojh = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ojh)
LABELS = ojh.LABELS


class LinearHead(nn.Module):
    def __init__(self, dim, n):
        super().__init__()
        self.drop = nn.Dropout(0.0)
        self.fc = nn.Linear(dim, n)

    def forward(self, x):
        return self.fc(self.drop(x))


def conf_stats(probs):
    conf, pred = probs.max(dim=1)
    return conf.tolist(), pred.tolist()


def bins_of(conf):
    out = {"<0.40": 0, "0.40-0.55": 0, "0.55-0.70": 0, ">=0.70": 0}
    for c in conf:
        if c < 0.40:
            out["<0.40"] += 1
        elif c < 0.55:
            out["0.40-0.55"] += 1
        elif c < 0.70:
            out["0.55-0.70"] += 1
        else:
            out[">=0.70"] += 1
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", default=os.path.expanduser("~/models/Qwen3-Embedding-0.6B"))
    ap.add_argument("--input", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--batch-size", type=int, default=8)
    ap.add_argument("--device", default="cpu")
    ap.add_argument("--max-length", type=int, default=128)
    args = ap.parse_args()

    rows = [json.loads(l) for l in Path(args.input).read_text(encoding="utf-8").splitlines() if l.strip()]
    texts = [r["text"] for r in rows]
    print("rows:", len(rows), flush=True)

    device = torch.device(args.device)
    tok, enc, frozen = ojh.load_encoder(args.model, device)
    enc_sha = ojh.digest(enc)

    lin_ck = torch.load(HERE / "artifacts/intent_head.pt", map_location="cpu")
    ptr_ck = torch.load(HERE / "artifacts/openjev_head.pt", map_location="cpu")
    for name, ck in (("linear", lin_ck), ("pointer", ptr_ck)):
        if ck.get("encoder_sha256") and ck["encoder_sha256"] != enc_sha:
            raise SystemExit("%s head was trained on a different encoder; refusing to run" % name)
    print("encoder sha matches both head checkpoints", flush=True)

    t0 = time.time()
    x = ojh.encode(texts, tok, enc, device, args.batch_size, args.max_length)
    encode_s = time.time() - t0
    print("encoded %d texts in %.1fs" % (len(texts), encode_s), flush=True)
    del enc

    lin = LinearHead(lin_ck["dim"], len(lin_ck["labels"]))
    lin.load_state_dict(lin_ck["state_dict"])
    lin.eval()
    with torch.no_grad():
        lprobs = F.softmax(lin(x), dim=1)

    ptr = ojh.PointerHead(ptr_ck["dim"], ptr_ck["hidden"], 0.0)
    ptr.load_state_dict(ptr_ck["state_dict"])
    ptr.eval()
    opts = ptr_ck["option_embeddings"]
    temp = float(ptr_ck.get("temperature") or 1.0)
    with torch.no_grad():
        plogits = ptr.option_logits(x, opts)
        abst = ptr.abstain(ptr.query(x)).squeeze(1)
        pprobs = F.softmax(plogits / temp, dim=1)

    lconf, lpred = conf_stats(lprobs)
    pconf, ppred = conf_stats(pprobs)

    per = []
    counts_lin = {l: 0 for l in LABELS}
    counts_ptr = {l: 0 for l in LABELS}
    same = 0
    confusion = {a: {b: 0 for b in LABELS} for a in LABELS}
    for i, r in enumerate(rows):
        li, pi = int(lpred[i]), int(ppred[i])
        counts_lin[LABELS[li]] += 1
        counts_ptr[LABELS[pi]] += 1
        if li == pi:
            same += 1
        confusion[LABELS[li]][LABELS[pi]] += 1
        per.append({
            "i": i,
            "session_id": r.get("session_id"),
            "ts": r.get("ts"),
            "text": r["text"],
            "len": len(r["text"]),
            "linear": {
                "label": LABELS[li],
                "conf": round(lconf[i], 4),
                "probs": {LABELS[j]: round(float(lprobs[i, j]), 4) for j in range(len(LABELS))},
            },
            "pointer": {
                "label": LABELS[pi],
                "conf": round(pconf[i], 4),
                "abstain": round(float(torch.sigmoid(abst[i])), 4),
                "probs": {LABELS[j]: round(float(pprobs[i, j]), 4) for j in range(len(LABELS))},
            },
        })

    def summ(counts, conf):
        n = len(conf)
        return {
            "n": n,
            "counts": counts,
            "pct": {k: round(100.0 * v / n, 1) for k, v in counts.items()},
            "mean_conf": round(sum(conf) / n, 4),
            "confidence_bins": bins_of(conf),
        }

    out = {
        "meta": {
            "input": args.input,
            "n_rows": len(rows),
            "model": args.model,
            "device": args.device,
            "encoder_sha256": enc_sha,
            "encoder_frozen_params": frozen,
            "encode_seconds": round(encode_s, 1),
            "max_length": args.max_length,
            "labels": LABELS,
            "pointer_temperature": temp,
            "note": "No gold labels exist for this set; this is a distribution probe, not a score.",
        },
        "linear": summ(counts_lin, lconf),
        "pointer": summ(counts_ptr, pconf),
        "agreement": {
            "n_same": same,
            "rate": round(same / len(rows), 4),
            "confusion_linear_to_pointer": confusion,
        },
        "rows": per,
    }
    Path(args.out).write_text(json.dumps(out, ensure_ascii=False, indent=1), encoding="utf-8")
    print(json.dumps({k: out[k] for k in ("linear", "pointer", "agreement")}, ensure_ascii=False, indent=1))
    print("wrote", args.out, flush=True)


if __name__ == "__main__":
    main()
