# -*- coding: utf-8 -*-
"""Train the dynamic intake decision model.

Architecture: an OpenJev-style "Choice" decision over a DYNAMIC candidate
slice. The label set is not fixed: it is rebuilt from the state that is
running when the message arrives.

  candidates = [chat, new, status, undecided]
              + [supplement:<t>, change:<t>, control:<t> for each running task t]

The utterance is embedded by the frozen Qwen3-Embedding-0.6B (production path,
RoleClassification). Every running task is embedded once with RoleNone and
cached by the runtime. A slot (action a, task t) is scored by the action
probe plus a correction the state earns:

  f0 = <u_s, w_a>          the utterance matches the action
  f1 = <u, v_t>            the utterance matches the task topic
  f2 = <u_s * v_s, w_a>    the action applied to THIS task
  f3 = f1 * f2             interaction
  f4 = ||u - v_t||         distance to the task topic
  f5 = <v_t, p>            the task IS the turn the person came from
  f6 = <u, p>              the utterance continues that turn

u_s and v_s are the per-dimension standardised vectors - the same
standardisation the fixed linear head uses. The correction sees the six
cosines AND a one-hot of the action it is correcting, so "the utterance
matches the running task" can raise supplement without raising new.

Training follows RLCD: a composite strictly proper scoring rule

  L = CE + 1.0 * Brier

followed by post-hoc temperature scaling fitted on the out-of-fold logits, so
the probability that comes out is the probability the head is right. A
confidence threshold turns a weak top-1 into an abstention, which the
runtime escalates to the LLM decision model instead of guessing.

Three stages
------------
1. The text prior. The ported Mac mini corpus (487 hand-written Chinese
   utterances plus web dialogue rows) teaches the probe what a new order,
   an addition, a correction, a control word and a chat line look like.
   This stage trains the probe only, on the task-free slice - the exact
   shape of the fixed linear head, so the probe starts where that head
   starts.
2. The state. The teacher corpus generated on the DGX Spark is
   state-aware by construction: a continuation knows the task it belongs
   to, and the same words appear with a near twin running.
3. The real rows. 139 hand-labelled real GUI utterances set the decision
   boundary and the class mix, which is nothing like the balanced corpus.

Two controls are trained on the very same data with the very same recipe,
differing in ONE thing only:

  fixed   - the same corpus, the same stages, the task-free slice and no
            state features at all. This is the fixed classifier.
  dynamic - the same, with the dynamic slice and the state.

The difference between the two is what the state is worth. The recorded
fixed head (Mac mini, full-precision encoder) reaches 0.770 on the real
rows; in the production GGUF space the same recipe on the same corpus
reaches 0.727, which is the number to beat here.
"""

import argparse
import base64
import collections
import csv
import io
import json
import os
import random
import struct
import sys

import torch
import torch.nn as nn
import torch.nn.functional as F

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
DATA = os.path.join(ROOT, "experiments", "intent_decision", "data")
OUT = os.path.join(ROOT, "experiments", "intent_decision", "artifacts")

ACTIONS = ["chat", "new", "status", "supplement", "change", "control", "undecided"]
ACTION_IDX = {a: i for i, a in enumerate(ACTIONS)}
PER_TASK_ACTIONS = ["supplement", "change", "control"]
ABSTAIN = "undecided"
# The state vector of the correction MLP: six task-scoped cosines, the
# action probe's own (bounded) opinion, FOUR GLOBAL state features, and a
# one-hot of the action the slot is for.
#
# The one-hot is what makes the correction a DECISION and not a score: "the
# utterance matches the running task" has to raise supplement and not raise
# new. The bounded probe value lets the correction know how sure the probe
# was before it overrules it.
#
# The global block is the one that was missing in v1. Without it the "new"
# slot is blind: it cannot see that something is running, so it can never
# learn "this sentence looks like an order, but it belongs to the task that
# is already running". That was the largest error class of the v1 head
# (supplement read as new).
NSTATE = 18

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


def action_of_slot(slot):
    return slot.split(":")[0]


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


def write_jsonl(path, records):
    with io.open(path, "w", encoding="utf-8") as f:
        for r in records:
            f.write(json.dumps(r, ensure_ascii=False) + "\n")


def load_vectors(path):
    vecs = {}
    for rec in read_jsonl(path):
        buf = base64.b64decode(rec["vec"])
        vecs[rec["id"]] = torch.tensor(struct.unpack("<%df" % (len(buf) // 4), buf), dtype=torch.float32)
    return vecs


def load_linear_predictions():
    path = os.path.join(ROOT, "reports", "intent_head_eval_2026-12-13", "intent_head_eval_191.csv")
    out = {}
    if not os.path.exists(path):
        return out
    with io.open(path, encoding="utf-8-sig", newline="") as f:
        for row in csv.DictReader(f):
            lab = (row.get("linear_label") or "").strip()
            if lab in LINEAR_LABEL:
                out[row["idx"]] = LINEAR_LABEL[lab]
    return out


LINEAR_PRED = load_linear_predictions()

# Set from the command line before the dataset is built.
CF_WEIGHT = 1.0

# The DIFFERENCE encoder, the same way: set from the command line
# before the dataset is built. It changes WHERE the previous turn's
# vector comes from (the classification space, so the difference is
# computed inside one role space) and whether the encoder reads it.
ENC_DIFF = 0


def candidate_slice(state):
    """The dynamic candidate list for one state, in a stable order."""
    cands = [("chat", ""), ("new", "")]
    # "How far along is it" is only a question when something is running.
    # With no task running there is no status to report, so the candidate
    # is not on the table - the slice is rebuilt from the state, and the
    # state says there is nothing to ask about.
    if state:
        cands.append(("status", ""))
    for t in state:
        for a in PER_TASK_ACTIONS:
            cands.append((a, t))
    cands.append((ABSTAIN, ""))
    return cands


class Head(nn.Module):
    def __init__(self, dim, hidden, mean=None, invscale=None, enc_hidden=0, enc_diff=False,
                 enc_task=False):
        super().__init__()
        self.dim = dim
        self.actions = nn.Parameter(torch.randn(len(ACTIONS), dim) * 0.02)
        self.mlp = nn.Sequential(nn.Linear(NSTATE, hidden), nn.ReLU(), nn.Linear(hidden, 1))
        self.bias = nn.Parameter(torch.zeros(len(ACTIONS)))
        # The TEXT encoder: a two layer MLP over the standardised
        # utterance, added to the linear probe as a residual.
        #
        # The probe is ONE linear map from 1024 dimensions to seven
        # actions, and it has to carry every distinction the words
        # make - including the ones the corpus says are one word apart
        # ("port is 22" against "change the port to 22"). A single
        # linear map cannot carve that boundary out of a space where
        # the two sentences are neighbours. The encoder gives the head
        # a non-linear read of the same vector, and the probe stays as
        # the residual baseline, so the encoder can only add to it.
        self.enc_hidden = int(enc_hidden)
        # The DIFFERENCE encoder.
        #
        # The probe and the state features answer "what does this
        # sentence look like" and "what is running". The human's
        # correction/supplement line answers a third question: "how does
        # this sentence differ from the PREVIOUS one". A probe on the
        # human rows measured that line at 0.700 with the utterance
        # alone and 0.775 with the difference added - and a SHUFFLED
        # previous turn dropped it to 0.675, so the gain is the
        # difference itself and not the geometry.
        #
        # The difference is a 1024-dim vector and the state block holds
        # only scalars, so it cannot go there: it goes into the TEXT
        # encoder, which is the one place that can read a vector.
        self.enc_diff = bool(enc_diff)
        self.enc_diff_dim = dim
        # The SLOT-CONDITIONED encoder. A diagnostic, not a deployable
        # head: the encoder reads the utterance AND the task vector of
        # the slot it scores, so the head can compare what the words
        # say with what the running task is about. The Go runtime scores
        # the encoder ONCE per message and hands the task content in as
        # six scalars, so a head like this cannot be shipped as it is.
        # It answers one question: would a runtime change pay off at all?
        self.enc_task = bool(enc_task)
        if self.enc_task and self.enc_diff:
            raise ValueError("enc_task and enc_diff are two different probes")
        if self.enc_hidden > 0:
            enc_in = dim * (2 if self.enc_diff else 1)
            if self.enc_task:
                enc_in = dim * 2
            self.enc1 = nn.Linear(enc_in, self.enc_hidden)
            self.enc2 = nn.Linear(self.enc_hidden, len(ACTIONS))
            # The encoder starts as a small residual: the head begins
            # where the linear probe was and learns away from it.
            nn.init.normal_(self.enc2.weight, std=0.01)
            nn.init.zeros_(self.enc2.bias)
        # Which blocks are LIVE. A block that is switched off has to
        # contribute exactly nothing - not its random initialisation.
        self.use_corr = True
        self.use_gate = True
        self.use_enc = self.enc_hidden > 0
        # The state gate: one offset per action and per running-state.
        #
        # The corpus says things the cosines cannot express: a fresh order
        # and a continuation of the running task are the SAME sentence, and
        # the only thing that separates them is whether something is
        # running. "How far along is it" only makes sense while a task
        # runs; "this belongs to the task that is already running" only
        # makes sense while one runs. A table of per-action offsets over
        # the running-state says exactly that, in a form the gradient can
        # find.
        self.gate = nn.Parameter(torch.zeros(len(ACTIONS), 2))
        self.register_buffer("mean", torch.zeros(dim))
        self.register_buffer("invscale", torch.ones(dim))
        if mean is not None:
            self.mean.copy_(mean)
            self.invscale.copy_(invscale)

    def forward(self, U, V, P, A, M):
        """U [B,D]  V [B,K,D]  P [B,D]  A [B,K]  M [B,K] -> scores [B,K]."""
        Wa = self.actions[A]                     # [B,K,D]
        Us = (U - self.mean) * self.invscale     # [B,D]
        Vs = (V - self.mean) * self.invscale     # [B,K,D]
        Ue = U.unsqueeze(1)                      # [B,1,D]
        Use = Us.unsqueeze(1)
        Pe = P.unsqueeze(1)                      # [B,1,D]
        has = (V.abs().sum(-1) > 0).to(U.dtype)  # [B,K]
        f0 = (Use * Wa).sum(-1)                  # [B,K]
        # The encoder reads the utterance ONCE, not once per slot: the
        # utterance does not depend on which action is being scored.
        # The slot-conditioned probe below is the one exception - it has
        # to read the task vector of the slot it scores.
        if self.use_enc and self.enc_hidden > 0:
            if self.enc_task:
                # Per slot, so this branch has to be self-contained: the
                # shared lines further down would overwrite a three
                # dimensional e with a two dimensional one. The task half
                # is zero for a slot that names no task, so the task-free
                # slots read exactly like the runtime's single-message
                # encoder does.
                Vm = Vs * has.unsqueeze(-1)                    # [B,K,D]
                Ux = Use.expand(-1, V.shape[1], -1)            # [B,K,D]
                h = F.relu(self.enc1(torch.cat([Ux, Vm], dim=-1)))   # [B,K,H]
                e = self.enc2(h)                               # [B,K,7]
                f0 = f0 + e.gather(2, A.unsqueeze(-1)).squeeze(-1)   # [B,K]
            else:
                if self.enc_diff:
                    # The difference to the previous turn, standardised the
                    # same way as the utterance. A row without a previous
                    # turn has a zero difference - which reads as "nothing
                    # changed", the honest answer for a first message.
                    Ps = (P - self.mean) * self.invscale     # [B,D]
                    Dd = Us - Ps
                    h = F.relu(self.enc1(torch.cat([Us, Dd], dim=1)))   # [B,H]
                else:
                    h = F.relu(self.enc1(Us))            # [B,H]
                e = self.enc2(h)                     # [B,7]
                # gather, not e[:, A]: a two dimensional index after a slice
                # keeps the sliced dimension, so e[:, A] would be [B,B,K]
                # instead of [B,K].
                f0 = f0 + e.gather(1, A)             # [B,K]
        raw1 = (Ue * V).sum(-1)                  # cos(u, task), unmasked
        f1 = raw1 * has
        f2 = (Use * Vs * Wa).sum(-1) * has
        f3 = f1 * f2
        f4 = (Ue - V).norm(dim=-1) * has
        f5 = (V * Pe).sum(-1) * has
        f6 = (Ue * Pe).sum(-1) * has
        state = torch.stack([f1, f2, f3, f4, f5, f6], dim=-1)
        # How sure the probe was. Bounded, because the probe's raw logit
        # scale is set by the standardisation and would drown the cosines.
        f0b = torch.tanh(f0 / 10.0).unsqueeze(-1)   # [B,K,1]
        # The GLOBAL state of the row, the same for every slot: something
        # is running, how well the utterance matches the running task,
        # whether it continues the previous turn, how many tasks run.
        #
        # This is what lets the task-free slots answer the question they
        # could not answer before. The "new" slot now knows that a task is
        # running and that the utterance matches it, so it can lose to the
        # supplement slot when the sentence really is an addition to the
        # running task - and it can still win when the sentence is a fresh
        # order that has nothing to do with what is running.
        n_slots = has.sum(-1)                        # [B]
        n_tasks = n_slots / float(len(PER_TASK_ACTIONS))
        has_task = (n_slots > 0).to(U.dtype)         # [B]
        masked = torch.where(has > 0, raw1, torch.full_like(raw1, -1e4))
        max_cos = masked.max(dim=-1).values          # [B]
        max_cos = torch.where(has_task > 0, max_cos, torch.zeros_like(max_cos))
        cos_prev = (U * P).sum(-1)                   # [B]
        n_norm = (n_tasks / 4.0).clamp(max=1.0)      # [B]
        glob = torch.stack([has_task, max_cos, cos_prev, n_norm], dim=-1).unsqueeze(1)
        glob = glob.expand(-1, A.shape[1], -1)       # [B,K,4]
        # Which action is being corrected. Without it the correction can
        # only say "this slot looks better", not "this slot is a
        # supplement of THIS task".
        oh = F.one_hot(A, num_classes=len(ACTIONS)).to(state.dtype)   # [B,K,7]
        state = torch.cat([state, f0b, glob, oh], dim=-1)     # [B,K,18]
        corr = self.mlp(state).squeeze(-1) if self.use_corr else torch.zeros_like(f0)
        # the gate is a property of the row, so every slot of the row
        # reads the same column
        gate_col = (n_slots > 0).to(torch.long).unsqueeze(1).expand(-1, A.shape[1])
        gate = self.gate[A, gate_col] if self.use_gate else torch.zeros_like(f0)
        s = f0 + corr + self.bias[A] + gate
        return s * M + (M - 1.0) * 1e4


class Packed:
    """The whole dataset as tensors, so an epoch is pure slicing."""

    def __init__(self, items, tvec, fixed=False):
        """fixed=True packs the task-free slice: the fixed classifier."""
        B = len(items)
        D = items[0]["u"].numel()
        K = len(ACTIONS) if fixed else max(len(it["cands"]) for it in items)
        self.U = torch.zeros(B, D)
        self.V = torch.zeros(B, K, D)
        self.P = torch.zeros(B, D)
        self.A = torch.zeros(B, K, dtype=torch.long)
        self.M = torch.zeros(B, K)
        self.Y = torch.zeros(B, dtype=torch.long)
        # YA is the ACTION of the target, not the slot it sits in. The slot
        # index depends on how many tasks are running, so a class weight
        # computed over the slot index would weigh positions, not classes.
        self.YA = torch.zeros(B, dtype=torch.long)
        self.W = torch.zeros(B)
        for i, it in enumerate(items):
            self.U[i] = it["u"]
            pv = it.get("prev_vec")
            # The fixed slice has no state at all - not even the previous
            # turn - so the "no state" control really is no state.
            if pv is not None and not fixed:
                self.P[i] = pv
            if fixed:
                for k, a in enumerate(ACTIONS):
                    self.A[i, k] = ACTION_IDX[a]
                    self.M[i, k] = 1.0
                self.Y[i] = ACTION_IDX[action_of_slot(it["ids"][it["target"]])]
                self.YA[i] = self.Y[i]
            else:
                for k, (a, t) in enumerate(it["cands"]):
                    self.A[i, k] = ACTION_IDX[a]
                    self.M[i, k] = 1.0
                    if t and t in tvec:
                        self.V[i, k] = tvec[t]
                self.Y[i] = it["target"]
                self.YA[i] = ACTION_IDX[action_of_slot(it["ids"][it["target"]])]
            self.W[i] = it["weight"]
        self.n = B
        self.dim = D

    def to(self, device):
        for name in ("U", "V", "P", "A", "M", "Y", "YA", "W"):
            setattr(self, name, getattr(self, name).to(device))
        return self

    def batch(self, idx):
        return (self.U[idx], self.V[idx], self.P[idx], self.A[idx], self.M[idx], self.Y[idx], self.W[idx])


def build_dataset():
    instances = read_jsonl(os.path.join(DATA, "instances.jsonl"))
    uvec = load_vectors(os.path.join(DATA, "utt_vecs.jsonl"))
    uvec_none = load_vectors(os.path.join(DATA, "utt_vecs_none.jsonl"))
    tvec = load_vectors(os.path.join(DATA, "task_vecs.jsonl"))
    out = []
    for ins in instances:
        u = uvec.get(ins["utt"])
        if u is None:
            continue
        cands = candidate_slice(ins["state"])
        ids = [a + (":" + t if t else "") for a, t in cands]
        target = ins["target"]
        if target not in ids:
            continue
        action = ins.get("action", "")
        # The primary instance is the one whose state is the state the
        # person really was in: the bound task alone for a bound action,
        # nothing running for a new order or a chat line.
        if action in ("supplement", "change", "control"):
            tid = target.split(":", 1)[1] if ":" in target else ""
            is_primary = bool(tid) and ins["state"] == [tid]
        else:
            is_primary = (not ins["state"]) and target == action
        # A counterfactual row is a fresh order stated while something is
        # running. The real ones carry the same invention as the teacher's:
        # both say "the words look like an order, so it is an order, even
        # with a task running". They are the only thing that keeps the
        # state gate from turning into "a task is running, so everything
        # is a continuation" - and they are also the only thing that can
        # take the gate away again.
        is_cf = bool(ins.get("source") == "real" and not is_primary) or bool(
            ins.get("source") == "synthetic" and action == "new" and ins.get("state"))
        out.append({
            "utt": ins["utt"],
            "idx": ins["idx"],
            "text": ins.get("text", ""),
            "u": u,
            "state": list(ins.get("state", [])),
            "cands": cands,
            "ids": ids,
            "target": ids.index(target),
            "weight": float(ins.get("weight", 1.0)) * (CF_WEIGHT if is_cf else 1.0),
            "patch": int(ins.get("patch", 0)),
            "ambiguous": bool(ins.get("ambiguous")),
            "source": ins.get("source", "real"),
            "action": action,
            "is_primary": is_primary,
            "prev_vec": prev_vec_of(ins, uvec_none, tvec, uvec if ENC_DIFF else None),
        })
    return out, tvec


def build_ported_rows(tvec):
    """The ported Mac mini rows (seed + web).

    They carry no task, so they can only teach the probe. That is exactly
    what they are for: the probe is the text prior, and the state-aware
    teacher corpus teaches the rest.

    The bound rows are attached to a running task anyway: a real
    continuation arrives while something runs, and the topic of the task
    it lands on is not always in the words. A row bound to an unrelated
    task is therefore not noise - it is the common case.
    """
    rows = read_jsonl(os.path.join(DATA, "fixed_texts.jsonl"))
    vecs = load_vectors(os.path.join(DATA, "fixed_vecs.jsonl"))
    # A ported row whose text IS a real row would leak the answer into
    # stage 1 and inflate the out-of-fold number. Those rows are dropped.
    real_texts = set()
    for s in read_jsonl(os.path.join(DATA, "seed.jsonl")):
        t = (s.get("text") or "").strip()
        if t:
            real_texts.add(t)
    task_ids = sorted(t for t in tvec if t.startswith("x"))
    rnd = random.Random(20261213)
    out = []
    dropped = 0
    for r in rows:
        u = vecs.get(r["id"])
        if u is None:
            continue
        if (r.get("text") or "").strip() in real_texts:
            dropped += 1
            continue
        action = r["action"]
        bound = ""
        if action in PER_TASK_ACTIONS and task_ids:
            bound = rnd.choice(task_ids)
        state = [bound] if bound else []
        cands = candidate_slice(state)
        ids = [a + (":" + t if t else "") for a, t in cands]
        target = "%s:%s" % (action, bound) if bound else action
        if target not in ids:
            continue
        out.append({
            "utt": r["id"],
            "idx": r["id"],
            "u": u,
            "state": state,
            "cands": cands,
            "ids": ids,
            "target": ids.index(target),
            "weight": 1.0,
            "source": "ported",
            "action": action,
            "is_primary": False,
            # The previous turn of a continuation is the order that opened
            # the task, so f5 (the task IS the turn the person came from)
            # reads 1. Without this the ported rows carry f5 = 0 while the
            # real ones carry f5 = 1, and the model reads that difference
            # backwards.
            "prev_task": bound,
            "prev_vec": tvec.get(bound) if bound else None,
        })
    if dropped:
        print("dropped %d ported rows that repeat a real utterance" % dropped, file=sys.stderr)
    return out


def prev_vec_of(ins, uvec_none, tvec, uvec=None):
    """The vector of the turn the person came from.

    It is an utterance in the real corpus and a task title in the teacher
    corpus. Both live in the same RoleNone space as the task vectors.

    The DIFFERENCE encoder needs the previous turn in the SAME space as
    the utterance: a difference across two role spaces carries the role
    offset on top of the content (the offset is 0.285 of a unit
    utterance). Measured on the human rows, the same-space difference
    beats the cross-space one: 103/139 against 101/139 on the six
    actions, 32/40 against 31/40 on the correction/supplement pair. So
    the previous UTTERANCE is taken from the classification file when
    that is available, and the cross-space vector is the fallback.
    """
    if uvec is not None:
        pv = uvec.get(ins.get("prev", ""))
        if pv is not None:
            return pv
    pv = uvec_none.get(ins.get("prev", ""))
    if pv is None:
        pv = tvec.get(ins.get("prev_task", ""))
    return pv


def standardiser(items):
    """Per-dimension mean/scale over the utterances, like the linear head."""
    M = torch.stack([it["u"] for it in items])
    mean = M.mean(dim=0)
    scale = M.std(dim=0)
    scale[scale < 1e-6] = 1.0
    return mean, 1.0 / scale


def fold_of(utt, folds):
    h = 0
    for ch in utt:
        h = (h * 131 + ord(ch)) & 0xFFFFFFFF
    return h % folds


def loss_on(model, pk, idx, cw=None, wmul=None, margin=0.0):
    U, V, P, A, M, Y, Wt = pk.batch(idx)
    s = model(U, V, P, A, M)
    logp = F.log_softmax(s, dim=1)
    ce = -logp.gather(1, Y.unsqueeze(1)).squeeze(1)
    p = logp.exp()
    onehot = F.one_hot(Y, num_classes=s.shape[1]).to(p.dtype)
    brier = ((p - onehot) ** 2).sum(1)
    w = Wt if cw is None else Wt * cw[Y]
    if wmul is not None:
        w = w * wmul
    # The MARGIN against the best wrong action.
    #
    # The gold action is already in the model's top two for 95% of the
    # real rows, and the raw accuracy is 86%. What is missing is not
    # evidence, it is SEPARATION: the right action is there and the head
    # still ranks another one first. A plain cross entropy has no reason
    # to widen that gap once the ranking is roughly right, so the margin
    # term asks for it explicitly - the gold action has to beat the best
    # slot of a DIFFERENT action by a fixed margin.
    #
    # The confuser is the best slot whose ACTION differs, not merely the
    # best other slot: two slots of the same action (the same action
    # bound to two different tasks) are the same decision as far as the
    # action-level metric is concerned, and pulling them apart would
    # fight the binding instead of the classification.
    if margin and margin > 0:
        gold_action = A.gather(1, Y.unsqueeze(1)).squeeze(1)
        wrong = (A != gold_action.unsqueeze(1)) & (M > 0)
        s_wrong = s.masked_fill(~wrong, -1e4)
        has_conf = wrong.any(dim=1)
        conf = s_wrong.max(dim=1).values
        s_gold = s.gather(1, Y.unsqueeze(1)).squeeze(1)
        pen = torch.clamp(margin - (s_gold - conf), min=0.0)
        pen = pen * has_conf.to(pen.dtype)
        brier = brier + margin * pen
    wsum = w.sum()
    if float(wsum) == 0:
        return None
    return (w * (ce + brier)).sum() / wsum


def logits_on(model, pk, idx):
    U, V, P, A, M, Y, Wt = pk.batch(idx)
    with torch.no_grad():
        s = model(U, V, P, A, M)
    keep = M.sum(dim=1).long()
    out = []
    for r in range(s.shape[0]):
        out.append(s[r, :keep[r]])
    return out


def ablated_logits(model, pk, idx):
    """Same weights, task-free candidate slice: a fixed classifier."""
    ABL = [(a, "") for a in ACTIONS]
    n = len(ABL)
    A = torch.zeros(len(idx), n, dtype=torch.long, device=pk.A.device)
    M = torch.zeros(len(idx), n, device=pk.M.device)
    for k, (a, _) in enumerate(ABL):
        A[:, k] = ACTION_IDX[a]
        M[:, k] = 1.0
    U, V, P = pk.U[idx], torch.zeros(len(idx), n, pk.dim, device=pk.V.device), pk.P[idx]
    with torch.no_grad():
        s = model(U, V, P, A, M)
    return [s[r] for r in range(s.shape[0])]


def fit_temperature(logits_list, labels):
    """Golden-section search for the temperature that minimises the Brier score.

    The NLL is the obvious objective and it is the wrong one here: a
    handful of confidently wrong rows dominate the mean, so the fit keeps
    raising the temperature until every probability is uniform and the
    abstention curve loses its usable range.

    The Brier score is bounded. A wrong row costs about 1 whatever the
    logit gap is, a right row costs (1 - p) squared. The temperature that
    minimises it is the one where the right answers are sharp and the
    wrong ones are not, which is exactly what the runtime needs from a
    confidence threshold.
    """
    def brier(T):
        tot = 0.0
        for lg, y in zip(logits_list, labels):
            z = lg / T
            p = torch.softmax(z, dim=0)
            onehot = torch.zeros_like(p)
            onehot[y] = 1.0
            tot += float(((p - onehot) ** 2).sum())
        return tot / max(1, len(labels))

    lo, hi = 0.25, 30.0
    for _ in range(60):
        m1 = lo + (hi - lo) / 3
        m2 = hi - (hi - lo) / 3
        if brier(m1) < brier(m2):
            hi = m2
        else:
            lo = m1
    return (lo + hi) / 2


def logit_gap_stats(logits_list, labels):
    """How wide the gaps between the top slot and the runner-up are."""
    gaps = []
    for lg, y in zip(logits_list, labels):
        v = lg.tolist()
        top = max(v)
        second = max([x for i, x in enumerate(v) if i != int(y)] or [top])
        gaps.append(top - second)
    gaps.sort()
    if not gaps:
        return {}
    return {
        "p50": round(gaps[len(gaps) // 2], 3),
        "p90": round(gaps[int(len(gaps) * 0.9)], 3),
        "max": round(gaps[-1], 3),
        "min": round(gaps[0], 3),
    }


def ece(probs, labels, bins=10):
    if not probs:
        return 0.0
    conf = [float(p.max()) for p in probs]
    pred = [int(p.argmax()) for p in probs]
    n = len(probs)
    total = 0.0
    for b in range(bins):
        lo, hi = b / bins, (b + 1) / bins
        idx = [i for i in range(n) if (conf[i] > lo or (b == 0 and conf[i] == lo)) and conf[i] <= hi]
        if not idx:
            continue
        acc = sum(1 for i in idx if pred[i] == labels[i]) / len(idx)
        avg = sum(conf[i] for i in idx) / len(idx)
        total += (len(idx) / n) * abs(acc - avg)
    return total


def per_class(pred, gold, classes):
    out = {}
    for c in classes:
        tp = sum(1 for p, g in zip(pred, gold) if p == c and g == c)
        fp = sum(1 for p, g in zip(pred, gold) if p == c and g != c)
        fn = sum(1 for p, g in zip(pred, gold) if p != c and g == c)
        prec = tp / (tp + fp) if (tp + fp) else 0.0
        rec = tp / (tp + fn) if (tp + fn) else 0.0
        f1 = 2 * prec * rec / (prec + rec) if (prec + rec) else 0.0
        out[c] = {"p": round(prec, 3), "r": round(rec, 3), "f1": round(f1, 3), "n": tp + fn}
    return out


def fit(model, pk, idx, epochs, lr, l2, seed, cw=None, probe_only=False, wmul=None,
         gate_lr=None, corr_lr=None, enc_lr=None, margin=0.0):
    """One training phase over a fixed set of rows.

    probe_only trains the action probe and the bias alone - the shape of
    the fixed linear head. The correction has nothing to learn without a
    state, so it stays at its initialisation.

    The state parts get their own learning rates. The probe's logits are
    an order of magnitude larger than the correction it has to cancel, and
    the fine-tune stage is short (a few thousand steps), so a single
    shared rate leaves the correction and the gate stuck near zero - the
    model then never learns what the state means, only what the words
    mean.
    """
    if len(idx) == 0 or epochs <= 0:
        return model
    corr_lr = 0.0 if corr_lr is None else float(corr_lr)
    gate_lr = 0.0 if gate_lr is None else float(gate_lr)
    enc_lr = 0.0 if enc_lr is None else float(enc_lr)
    # Which blocks are LIVE. A block that is switched off contributes
    # EXACTLY nothing.
    #
    # This is what made the round-2 numbers unreadable: a parameter
    # group that is not in the optimizer is not "frozen", it is
    # UNTRAINED - and an untrained correction MLP still sits in the
    # forward pass, adding its random initialisation to every score.
    # The round-2 winner ran with corr-lr 0, so the state correction
    # was noise and every state gain came from the candidate slice
    # alone. Now a frozen block is switched off, and a trained block is
    # always inside an optimizer.
    model.use_corr = (not probe_only) and corr_lr > 0
    model.use_gate = (not probe_only) and gate_lr > 0
    model.use_enc = (model.enc_hidden > 0) and enc_lr > 0
    enc_params = []
    if model.enc_hidden > 0:
        enc_params = list(model.enc1.parameters()) + list(model.enc2.parameters())
    groups = [{"params": [model.actions, model.bias], "lr": lr}]
    if enc_params:
        groups.append({"params": enc_params, "lr": enc_lr})
    if not probe_only:
        groups.append({"params": list(model.mlp.parameters()), "lr": corr_lr})
        groups.append({"params": [model.gate], "lr": gate_lr})
    opt = torch.optim.Adam(groups, lr=lr, weight_decay=l2)
    g = torch.Generator(device="cpu").manual_seed(seed)
    for ep in range(epochs):
        model.train()
        perm = idx[torch.randperm(len(idx), generator=g).to(idx.device)]
        for i in range(0, len(perm), 64):
            b = perm[i:i + 64]
            wm = None if wmul is None else wmul[b]
            loss = loss_on(model, pk, b, cw, wm, margin)
            if loss is None:
                continue
            opt.zero_grad()
            loss.backward()
            opt.step()
    return model


def class_weights(pk, idx):
    """The class mix of the training rows, as the linear head used it."""
    Y = pk.YA[idx]
    counts = torch.bincount(Y, minlength=len(ACTIONS)).float().clamp(min=1)
    return (counts.sum() / (len(ACTIONS) * counts)).to(pk.U.device)


def train_stages(model, pk, items, cfg, seed, stage_epoch, stage_lr, probe_only=False, cw=None):
    """Stage 2 or 3: train on a slice of the rows."""
    idx = torch.tensor([i for i, d in enumerate(items) if d["source"] != "real"]
                       if stage_epoch >= 0 else [], dtype=torch.long, device=pk.U.device)
    if cw is None and cfg.get("balance") and len(idx):
        # The teacher corpus is not balanced by traffic: the hard case is a
        # continuation, so the corpus holds three times as many supplements
        # as fresh orders. Left alone, that mix becomes the head's prior
        # and the head under-predicts "new" - which is the commonest thing
        # people say. The class weights undo the mix, not the content.
        cw = class_weights(pk, idx)
    return fit(model, pk, idx, stage_epoch, stage_lr, cfg["l2"], seed, cw, probe_only,
               gate_lr=cfg.get("gate_lr"), corr_lr=cfg.get("corr_lr"),
               enc_lr=cfg.get("enc_lr"), margin=cfg.get("margin", 0.0))


def train_real(model, pk, items, cfg, seed):
    """Stage 3: the real rows set the boundary, with a slice of the
    corpus alive so the probe does not forget the prior."""
    real = [i for i, d in enumerate(items) if d["source"] == "real"]
    syn = [i for i, d in enumerate(items) if d["source"] != "real"]
    dev = pk.U.device
    real_t = torch.tensor(real, dtype=torch.long, device=dev)
    keep = int(len(real) * cfg["synth_mix"])
    if keep > 0 and syn:
        g = torch.Generator(device="cpu").manual_seed(seed + 5)
        pick = torch.tensor(syn, dtype=torch.long, device=dev)
        if cfg.get("balance"):
            # Draw the corpus slice class by class, so the slice keeps the
            # corpus's diversity without carrying its skew into the stage
            # that is supposed to reproduce the real traffic.
            by_cls = collections.defaultdict(list)
            for i in pick.tolist():
                by_cls[int(pk.YA[i])].append(i)
            chosen = []
            per = max(1, keep // max(1, len(by_cls)))
            for cls in sorted(by_cls):
                ids = torch.tensor(by_cls[cls], dtype=torch.long)
                # the permutation is drawn on the cpu (the generator is a
                # cpu generator), so the index has to be applied before the
                # ids move to the device
                ids = ids[torch.randperm(len(ids), generator=g)[:per]].to(dev)
                chosen.append(ids)
            pick = torch.cat(chosen) if chosen else pick[:0]
        else:
            pick = pick[torch.randperm(len(pick), generator=g)[:keep].to(dev)]
        # The human-reviewed corpus rows must be IN the slice. The final
        # stage trains on the real rows plus a random corpus slice (keep =
        # len(real) * synth_mix, a few hundred rows out of 23k), so a
        # relabelled row that is not forced in never reaches the head and
        # the whole patch is a no-op.
        if cfg.get("force_patched"):
            forced = [i for i in syn if int(items[i].get("patch", 0)) == 1]
            if forced:
                have = set(pick.tolist())
                miss = [i for i in forced if i not in have]
                if miss:
                    pick = torch.cat([pick, torch.tensor(miss, dtype=torch.long, device=dev)])
                    print("forced patched corpus rows into the slice:", len(miss), file=sys.stderr)
        mix = torch.cat([real_t, pick])
    else:
        mix = real_t
    # The real rows carry more weight than the corpus rows in this
    # stage. The corpus is class balanced; the traffic is not (59% new
    # orders, 1.4% chat). Letting the corpus outvote the real rows
    # teaches the head a prior nobody has.
    real_set = set(real)
    # the multiplier is indexed by the packed row, because that is what the
    # shuffled permutation carries
    wmul = torch.ones(pk.n, dtype=torch.float32, device=dev)
    for i in mix.tolist():
        if i in real_set:
            wmul[i] = cfg["real_weight"]
    # The correction class is the one the human set teaches worst: the
    # whole traffic says "supplement" far more often than "correction",
    # and the head inherits that asymmetry. Six of the nine unambiguous
    # errors are one direction - the human said CORRECTION and the head
    # said SUPPLEMENT, on rows that carry an explicit correction cue
    # ("rewrite it", "change it to", "redeploy", "I meant"). This knob
    # lets the fine-tune push that one class up without touching the
    # rest of the mix.
    up = float(cfg.get("change_upweight", 0.0))
    if up > 0:
        want = ACTION_IDX["change"]
        for i in mix.tolist():
            if int(pk.YA[i]) == want:
                wmul[i] = wmul[i] * up
    return fit(model, pk, mix, cfg["finetune_epochs"], cfg["finetune_lr"], cfg["l2"], seed + 7,
               None, False, wmul, gate_lr=cfg.get("gate_lr"), corr_lr=cfg.get("corr_lr"),
               enc_lr=cfg.get("enc_lr"), margin=cfg.get("margin", 0.0))


def main():
    # The dataset directory can be pointed somewhere else. The vectors of
    # this machine and the vectors of a dgx spark are not bit for bit the
    # same, so the head that ships is trained on the production vectors
    # and kept apart from the screening runs that use the dgx ones.
    global DATA
    ap = argparse.ArgumentParser()
    ap.add_argument("--pretrain-epochs", type=int, default=60)
    ap.add_argument("--state-epochs", type=int, default=40)
    ap.add_argument("--finetune-epochs", type=int, default=60)
    ap.add_argument("--lr", type=float, default=3e-3)
    ap.add_argument("--state-lr", type=float, default=1e-3)
    ap.add_argument("--finetune-lr", type=float, default=6e-4)
    ap.add_argument("--l2", type=float, default=1e-4)
    ap.add_argument("--hidden", type=int, default=32)
    ap.add_argument("--folds", type=int, default=5)
    ap.add_argument("--seed", type=int, default=7)
    ap.add_argument("--synth-mix", type=float, default=1.0)
    ap.add_argument("--real-weight", type=float, default=3.0,
                    help="how much the real rows weigh in the fine-tune")
    ap.add_argument("--force-patched", type=int, default=0,
                    help="force the human-reviewed corpus rows into the final slice")
    ap.add_argument("--ported-in-state", type=int, default=0,
                    help="train the state stages on the ported corpus too "
                         "(its tasks are random, so it teaches the probe, not the state)")
    ap.add_argument("--gate-lr", type=float, default=0.01,
                    help="learning rate of the state gate")
    ap.add_argument("--corr-lr", type=float, default=0.003,
                    help="learning rate of the state correction")
    ap.add_argument("--enc-hidden", type=int, default=0,
                    help="width of the text MLP encoder (0 = linear probe only)")
    ap.add_argument("--enc-lr", type=float, default=0.0,
                    help="learning rate of the text encoder (0 = the encoder is off)")
    ap.add_argument("--enc-diff", type=int, default=0,
                    help="1 = the text encoder also reads the DIFFERENCE to "
                         "the previous turn (the human's correction/supplement "
                         "line lives there; 0 = the utterance alone)")
    ap.add_argument("--enc-task", type=int, default=0,
                    help="1 = the encoder reads the utterance AND the task "
                         "vector of the slot it scores (a diagnostic probe: "
                         "the Go runtime cannot express this head, so no "
                         "head file is written)")
    ap.add_argument("--balance", type=int, default=1,
                    help="class-balance the teacher corpus in the state stages")
    ap.add_argument("--change-upweight", type=float, default=1.0,
                    help="how much the correction rows weigh in the "
                         "fine-tune on the real rows")
    ap.add_argument("--margin-weight", type=float, default=0.0,
                    help="the margin the gold action has to keep over the "
                         "best slot of a different action (0 = off)")
    ap.add_argument("--cf-weight", type=float, default=1.0,
                    help="how much the counterfactual real rows weigh "
                         "(a fresh order while a task is running)")
    ap.add_argument("--data", default=DATA,
                    help="the dataset directory (default: the data "
                         "directory of this checkout)")
    ap.add_argument("--device", default="auto")
    ap.add_argument("--no-control", action="store_true",
                    help="skip the fixed-classifier control (the screening "
                         "runs do not need it; the report does, once)")
    ap.add_argument("--out", default=os.path.join(OUT, "decision_head.json"))
    ap.add_argument("--report", default=os.path.join(OUT, "train_report.json"))
    ap.add_argument("--parity", default=os.path.join(OUT, "parity.json"))
    ap.add_argument("--dump-probs", default="",
                    help="write the per-row probabilities here: the abstain "
                         "curve has to be recomputable for any subset of the "
                         "rows, and the old rows and the new rows are "
                         "different populations")
    args = ap.parse_args()
    DATA = args.data
    torch.manual_seed(args.seed)
    os.makedirs(OUT, exist_ok=True)
    global CF_WEIGHT
    CF_WEIGHT = args.cf_weight
    global ENC_DIFF
    ENC_DIFF = int(args.enc_diff)

    device = args.device
    if device == "auto":
        device = "cuda" if torch.cuda.is_available() else "cpu"
    print("device:", device, file=sys.stderr)

    data, tvec = build_dataset()
    fixed_rows = build_ported_rows(tvec)
    allu = data + fixed_rows
    mean, invscale = standardiser(allu)
    print("instances:", len(data), "tasks:", len(tvec), "ported:", len(fixed_rows),
          "real:", sum(1 for d in data if d["source"] == "real"),
          "synthetic:", sum(1 for d in data if d["source"] != "real"), file=sys.stderr)

    cfg = {
        "lr": args.lr,
        "state_lr": args.state_lr,
        "finetune_lr": args.finetune_lr,
        "l2": args.l2,
        "hidden": args.hidden,
        "seed": args.seed,
        "pretrain_epochs": args.pretrain_epochs,
        "state_epochs": args.state_epochs,
        "finetune_epochs": args.finetune_epochs,
        "synth_mix": args.synth_mix,
        "real_weight": args.real_weight,
        "force_patched": args.force_patched,
        "ported_in_state": args.ported_in_state,
        "balance": args.balance,
        "cf_weight": args.cf_weight,
        "margin": args.margin_weight,
        "change_upweight": args.change_upweight,
        "gate_lr": args.gate_lr,
        "corr_lr": args.corr_lr,
        "enc_hidden": args.enc_hidden,
        "enc_lr": args.enc_lr,
        "enc_diff": int(args.enc_diff),
        "enc_task": int(args.enc_task),
        "no_control": bool(args.no_control),
    }
    folds = args.folds
    oof = {}
    for f in range(folds):
        tr = [d for d in data if fold_of(d["utt"], folds) != f]
        va = [d for d in data if fold_of(d["utt"], folds) == f]
        stage_items = tr + (fixed_rows if cfg["ported_in_state"] else [])
        # ---- the dynamic model -----------------------------------------
        pk = Packed(stage_items, tvec).to(device)
        model = Head(pk.dim, cfg["hidden"], mean.to(device), invscale.to(device),
                     enc_hidden=cfg["enc_hidden"], enc_diff=bool(cfg["enc_diff"]),
                     enc_task=bool(cfg["enc_task"])).to(device)
        stage1(model, fixed_rows, tvec, cfg, mean, invscale, device, cfg["seed"] + f)
        train_stages(model, pk, stage_items, cfg, cfg["seed"] + f, cfg["state_epochs"], cfg["state_lr"])
        train_real(model, pk, stage_items, cfg, cfg["seed"] + f)
        # ---- the fixed classifier: same rows, same stages, no state -----
        # It is the control the report needs, and it costs as much as
        # the dynamic model. The screening runs skip it and the winner
        # is re-run with it.
        fixed = None
        pk_f = None
        if not cfg["no_control"]:
            pk_f = Packed(stage_items, tvec, fixed=True).to(device)
            fixed = Head(pk_f.dim, cfg["hidden"], mean.to(device), invscale.to(device),
                         enc_hidden=cfg["enc_hidden"], enc_diff=bool(cfg["enc_diff"]),
                         enc_task=bool(cfg["enc_task"])).to(device)
            stage1(fixed, fixed_rows, tvec, cfg, mean, invscale, device, cfg["seed"] + f)
            train_stages(fixed, pk_f, stage_items, cfg, cfg["seed"] + f, cfg["state_epochs"], cfg["state_lr"],
                         probe_only=True)
            train_real(fixed, pk_f, stage_items, cfg, cfg["seed"] + f)
        # the validation rows are packed on their own: the training pack
        # holds the other folds, so an index into one is not an index into
        # the other.
        pk_va = Packed(va, tvec).to(device)
        pk_fva = Packed(va, tvec, fixed=True).to(device) if fixed is not None else None
        idx = torch.tensor([i for i, d in enumerate(va) if d.get("is_primary") and d["source"] == "real"],
                           dtype=torch.long, device=device)
        lgs = logits_on(model, pk_va, idx)
        abl = ablated_logits(model, pk_va, idx)
        fxs = fixed_logits(fixed, pk_fva, idx) if fixed is not None else [torch.zeros(1)] * len(idx)
        for d, lg, ab, fx in zip([va[i] for i in idx.tolist()], lgs, abl, fxs):
            oof[d["utt"]] = (lg.cpu(), ab.cpu(), fx.cpu(), d)
        print("fold", f, "trained on", len(tr), "scored", len(idx), file=sys.stderr)
        # The packed tensors of a fold are [rows, slots, 1024] float32 -
        # several gigabytes each, and they are rebuilt for every fold. The
        # next fold allocates its own copy while this one is still
        # referenced, and on a 128 GB machine that is the difference
        # between four parallel runs and an OOM kill.
        del pk, pk_va
        if fixed is not None:
            del pk_f, pk_fva
        if device == "cuda":
            torch.cuda.empty_cache()

    all_lgs = [v[0] for v in oof.values()]
    all_labels = [v[3]["target"] for v in oof.values()]
    temp = fit_temperature(all_lgs, all_labels)
    gaps = logit_gap_stats(all_lgs, all_labels)
    print("temperature:", round(temp, 3), "logit gaps:", json.dumps(gaps), file=sys.stderr)

    p_items = [v[3] for v in oof.values()]
    p_probs = [torch.softmax(lg / temp, dim=0) for lg, _, _, _ in oof.values()]
    p_labels = all_labels
    p_pred = [int(p.argmax()) for p in p_probs]
    pooled_slot = sum(1 for a, b in zip(p_pred, p_labels) if a == b) / max(1, len(p_labels))
    p_act_pred = [common(action_of_slot(p_items[i]["ids"][a])) for i, a in enumerate(p_pred)]
    p_act_gold = [common(action_of_slot(p_items[i]["ids"][y])) for i, y in enumerate(p_labels)]
    pooled_act = sum(1 for a, b in zip(p_act_pred, p_act_gold) if a == b) / max(1, len(p_labels))
    p_abl = [common(ACTIONS[int(torch.softmax(ab / temp, dim=0).argmax())]) for _, ab, _, _ in oof.values()]
    pooled_abl = sum(1 for a, b in zip(p_abl, p_act_gold) if a == b) / max(1, len(p_labels))
    p_fix = [common(ACTIONS[int(torch.softmax(fx / temp, dim=0).argmax())]) for _, _, fx, _ in oof.values()]
    pooled_fix = sum(1 for a, b in zip(p_fix, p_act_gold) if a == b) / max(1, len(p_labels))
    if cfg["no_control"]:
        # the control was not trained in this run: say so instead of
        # reporting a number that means nothing
        pooled_fix = None
        p_fix = []
    lin_ok = 0
    lin_n = 0
    for i, d in enumerate(p_items):
        lab = LINEAR_PRED.get(str(d["idx"]))
        if lab is None:
            continue
        lin_n += 1
        if lab == p_act_gold[i]:
            lin_ok += 1
    pooled_linear = (lin_ok / lin_n) if lin_n else 0.0

    if args.dump_probs:
        # the per-row probabilities. A curve over a pool of two different
        # populations hides what happens in each of them, and a curve
        # without the rows cannot be recomputed afterwards.
        with io.open(args.dump_probs, "w", encoding="utf-8") as f:
            for i, d in enumerate(p_items):
                pr = p_probs[i]
                f.write(json.dumps({
                    "idx": str(d.get("idx")),
                    "utt": d.get("utt"),
                    "gold": p_act_gold[i],
                    "pred": p_act_pred[i],
                    "conf": round(float(pr.max()), 6),
                    "probs": [round(float(x), 6) for x in pr],
                    "ids": list(d.get("ids", [])),
                    "ambiguous": bool(d.get("ambiguous")),
                }, ensure_ascii=False) + "\n")
        print("dumped per-row probabilities:", args.dump_probs, file=sys.stderr)

    classes = ["new", "chat", "supplement", "change", "control"]
    detail = {
        "dynamic": per_class(p_act_pred, p_act_gold, classes),
        "fixed": per_class(p_fix, p_act_gold, classes) if p_fix else {},
        "ablated": per_class(p_abl, p_act_gold, classes),
        "linear": per_class([LINEAR_PRED.get(str(d["idx"]), "") for d in p_items], p_act_gold, classes),
    }

    # The abstain curve is where the runtime's tau is picked from, so it is
    # measured the way the operator sees it: an action-level hit (status and
    # control collapse into one class) on the rows the head would answer.
    curve = {}
    for thr in [round(0.30 + 0.02 * i, 2) for i in range(0, 34)]:
        acc = [i for i, p in enumerate(p_probs) if float(p.max()) >= thr]
        if not acc:
            continue
        hit = sum(1 for i in acc if p_act_pred[i] == p_act_gold[i]) / len(acc)
        curve[str(thr)] = {"acc": round(hit, 4), "coverage": round(len(acc) / len(p_labels), 3)}

    # The tau that the runtime uses: the confidence below which the head
    # abstains and the LLM decides. The bar is the operator's: the answers
    # the local model actually gives have to be at least 95% right, so the
    # threshold is the lowest one whose accepted set keeps that accuracy
    # while still covering a useful share of the traffic.
    tau = 0.5
    target_acc = 0.95
    min_coverage = 0.30
    for thr in sorted(curve, key=lambda x: float(x)):
        c = curve[thr]
        if c["acc"] >= target_acc and c["coverage"] >= min_coverage:
            tau = float(thr)
            break
    else:
        # nothing reaches the bar: take the threshold with the best accuracy
        if curve:
            best = max(curve.items(), key=lambda kv: (kv[1]["acc"], kv[1]["coverage"]))
            tau = float(best[0])
    op = curve.get(str(tau), {})

    # the wrong rows, one by one: a number without the rows behind it
    # cannot be argued with
    errors = []
    for i, d in enumerate(p_items):
        gold_act = common(action_of_slot(d["ids"][p_labels[i]]))
        pred_act = common(action_of_slot(d["ids"][p_pred[i]]))
        if gold_act == pred_act:
            continue
        errors.append({
            "idx": str(d["idx"]),
            "text": d.get("text", ""),
            "gold": gold_act,
            "pred": pred_act,
            "ambiguous": bool(d.get("ambiguous")),
            "conf": round(float(p_probs[i].max()), 4),
            "state": list(d.get("state", [])),
        })
    n_amb = sum(1 for e in errors if e["ambiguous"])
    clear_n = sum(1 for d in p_items if not d.get("ambiguous"))
    clear_ok = sum(1 for i, d in enumerate(p_items)
                   if not d.get("ambiguous")
                   and common(action_of_slot(d["ids"][p_pred[i]])) == common(action_of_slot(d["ids"][p_labels[i]])))
    summary = {
        "n": len(p_labels),
        "clear_n": clear_n,
        "clear_acc": round(clear_ok / clear_n, 4) if clear_n else 0.0,
        "errors": errors,
        "error_ambiguous": n_amb,
        "error_clear": len(errors) - n_amb,
        "slot_acc": round(pooled_slot, 4),
        "act_acc": round(pooled_act, 4),
        "fixed_acc": round(pooled_fix, 4) if pooled_fix is not None else None,
        "state_gain": round(pooled_act - pooled_fix, 4) if pooled_fix is not None else None,
        "ablated_acc": round(pooled_abl, 4),
        "linear_acc": round(pooled_linear, 4),
        "ece": round(ece(p_probs, p_labels), 4),
        "temperature": round(temp, 3),
        "abstain_curve": curve,
        "operating_point": {
            "tau": tau,
            "target_acc": target_acc,
            "coverage": op.get("coverage", 0.0),
            "accepted_acc": op.get("acc", 0.0),
        },
        "per_class": detail,
        "config": cfg,
    }
    print(json.dumps(summary, ensure_ascii=False, indent=2))

    # ---- the shipped head: trained on everything ------------------------
    stage_items = data + (fixed_rows if cfg["ported_in_state"] else [])
    pk_all = Packed(stage_items, tvec).to(device)
    final = Head(pk_all.dim, cfg["hidden"], mean.to(device), invscale.to(device),
                  enc_hidden=cfg["enc_hidden"], enc_diff=bool(cfg["enc_diff"]),
                  enc_task=bool(cfg["enc_task"])).to(device)
    stage1(final, fixed_rows, tvec, cfg, mean, invscale, device, cfg["seed"])
    train_stages(final, pk_all, stage_items, cfg, cfg["seed"], cfg["state_epochs"], cfg["state_lr"])
    train_real(final, pk_all, stage_items, cfg, cfg["seed"])
    # The exported weights have to describe the model the RUNTIME sees.
    # A block that was switched off is exported as zeros, not as the
    # random initialisation it was left with: an untrained correction
    # MLP that still sits in the score is noise the runtime would
    # happily add to every decision.
    weights = {
        "actions": final.actions.detach().cpu().numpy().tolist(),
        "bias": final.bias.detach().cpu().numpy().tolist(),
        "mean": mean.numpy().tolist(),
        "invscale": invscale.numpy().tolist(),
    }
    if final.use_corr:
        weights["mlp0_w"] = final.mlp[0].weight.detach().cpu().numpy().tolist()
        weights["mlp0_b"] = final.mlp[0].bias.detach().cpu().numpy().tolist()
        # Linear(hidden, 1) keeps its weight as [1, hidden]; the Go
        # runtime reads the hidden layer as a flat vector.
        weights["mlp2_w"] = final.mlp[2].weight.detach().cpu().numpy().flatten().tolist()
        weights["mlp2_b"] = final.mlp[2].bias.detach().cpu().numpy().tolist()
    else:
        weights["mlp0_w"] = [[0.0] * NSTATE for _ in range(cfg["hidden"])]
        weights["mlp0_b"] = [0.0] * cfg["hidden"]
        weights["mlp2_w"] = [0.0] * cfg["hidden"]
        weights["mlp2_b"] = [0.0]
    if final.use_gate:
        weights["gate"] = final.gate.detach().cpu().numpy().tolist()
    else:
        weights["gate"] = [[0.0, 0.0] for _ in ACTIONS]
    if final.use_enc and final.enc_hidden > 0:
        weights["enc1_w"] = final.enc1.weight.detach().cpu().numpy().tolist()
        weights["enc1_b"] = final.enc1.bias.detach().cpu().numpy().tolist()
        weights["enc2_w"] = final.enc2.weight.detach().cpu().numpy().tolist()
        weights["enc2_b"] = final.enc2.bias.detach().cpu().numpy().tolist()
    head = {
        "version": 1,
        "kind": "intent-decision-pointer",
        "actions": ACTIONS,
        "per_task_actions": PER_TASK_ACTIONS,
        "abstain": ABSTAIN,
        "dim": pk_all.dim,
        "feature": NSTATE,
        "hidden": cfg["hidden"],
        "temperature": temp,
        "tau": tau,
        "tau_s": tau,
        "encoder": "qwen3-embedding-0.6b",
        "utterance_role": "classification",
        "task_role": "none",
        "prev_role": "none",
        "enc_hidden": final.enc_hidden,
        # The parameter count is the point of this round: the text path
        # grew from one linear map to a two layer encoder.
        "params": int(sum(x.numel() for x in final.parameters())),
        "params_probe": int(final.actions.numel() + final.bias.numel()),
        "weight": weights,
        "cv": summary,
    }
    if cfg["enc_task"]:
        # A slot-conditioned encoder cannot be shipped: the Go runtime
        # reads the encoder ONCE per message and has no way to see the
        # task vector, so a head like this would quietly score as if
        # the task half were missing. The head file is NOT written -
        # this run is a probe, and its artefacts are the report and the
        # per-row probabilities.
        print("diagnostic run: no head exported (slot-conditioned encoder)",
              file=sys.stderr)
    else:
        with io.open(args.out, "w", encoding="utf-8") as f:
            f.write(json.dumps(head, ensure_ascii=False))
    with io.open(args.report, "w", encoding="utf-8") as f:
        f.write(json.dumps(summary, ensure_ascii=False, indent=2))
    print("wrote", args.out, "tau", tau, file=sys.stderr)
    if cfg["enc_task"]:
        print("diagnostic run: parity fixture skipped", file=sys.stderr)
        return 0

    # The parity fixture: the Go runtime must reproduce the SHIPPED head.
    # The out-of-fold numbers come from the fold models, but the runtime
    # loads the head trained on everything - so the fixture is recomputed
    # with that head, and the action is the one the runtime returns
    # (abstention included).
    # The fixture has to exercise the state path too: a case with a
    # running task and a previous turn, so the Go runtime reproduces the
    # pointer and not only the action.
    cases = []
    prim = [(i, d) for i, d in enumerate(data)
            if d.get("is_primary") and d["source"] == "real"]
    if prim:
        pidx = torch.tensor([i for i, _ in prim], dtype=torch.long, device=device)
        plgs = logits_on(final, pk_all, pidx)
        for (i, d), lg in zip(prim, plgs):
            pr = torch.softmax(lg / temp, dim=0)
            slot = d["ids"][int(pr.argmax())]
            act = action_of_slot(slot)
            tid = slot.split(":")[1] if ":" in slot else ""
            conf = float(pr.max())
            if conf < tau:
                # the runtime abstains: it reports the abstain action and
                # drops the task
                act, tid = ABSTAIN, ""
            tasks = []
            for t in d.get("state", []):
                v = tvec.get(t)
                if v is None:
                    continue
                tasks.append({"id": t, "vec": v.tolist()})
            cases.append({
                "u": d["u"].tolist(),
                "tasks": tasks,
                "prev": (d["prev_vec"].tolist() if d.get("prev_vec") is not None else []),
                "want": {"action": act, "task_id": tid,
                         "probs": [round(x, 6) for x in pr.tolist()]},
            })
            if len(cases) >= 16:
                break
    with io.open(args.parity, "w", encoding="utf-8") as f:
        f.write(json.dumps({"head": "decision_head.json", "cases": cases}, ensure_ascii=False))
    return 0


def stage1(model, fixed_rows, tvec, cfg, mean, invscale, device, seed):
    """Stage 1: the text prior, on the task-free slice, probe only."""
    pk = Packed(fixed_rows, tvec, fixed=True).to(device)
    idx = torch.arange(pk.n, dtype=torch.long, device=device)
    cw = class_weights(pk, idx)
    return fit(model, pk, idx, cfg["pretrain_epochs"], cfg["lr"], cfg["l2"], seed, cw, probe_only=True,
               gate_lr=0.0, corr_lr=0.0, enc_lr=cfg.get("enc_lr"))


def fixed_logits(model, pk, idx):
    """The logits of the fixed classifier: seven actions, no state."""
    n = len(ACTIONS)
    U = pk.U[idx]
    V = torch.zeros(len(idx), n, pk.dim, device=pk.V.device)
    P = pk.P[idx]
    A = torch.zeros(len(idx), n, dtype=torch.long, device=pk.A.device)
    M = torch.ones(len(idx), n, device=pk.M.device)
    for k, a in enumerate(ACTIONS):
        A[:, k] = ACTION_IDX[a]
    with torch.no_grad():
        s = model(U, V, P, A, M)
    return [s[r] for r in range(s.shape[0])]


if __name__ == "__main__":
    sys.exit(main())
