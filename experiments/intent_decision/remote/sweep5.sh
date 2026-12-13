#!/bin/bash
# Sweep 5: the v2 state path (global context block) on the rebuilt corpus.
#
# The knob that matters now is --cf-weight: how hard the counterfactual
# rows (a fresh order while a task is running) push back against the state
# gate. At 1.0 they win often enough to make "a task is running" mean
# nothing; at 0 the gate is the corpus semantics ("the person continued").
cd /home/znsoft/id_data/experiments/intent_decision
PY=/home/znsoft/venvs/intent/bin/python

run() {
  tag=$1; shift
  echo "=== $tag : $@" >> sweep5.log
  $PY train_decision_head.py --device cuda \
    --report artifacts/report_$tag.json \
    --out artifacts/head_$tag.json \
    --parity artifacts/parity_$tag.json \
    "$@" > artifacts/log_$tag.txt 2>&1
  echo "--- $tag exit=$?" >> sweep5.log
  $PY - <<'EOF' >> sweep5.log
import json
try:
    j = json.load(open("artifacts/report_%s.json" % "$tag", encoding="utf-8"))
    print("    act=%.4f clear=%.4f fixed=%.4f abl=%.4f ece=%s T=%s op=%s" % (
        j["act_acc"], j["clear_acc"], j["fixed_acc"], j["ablated_acc"],
        j["ece"], j["temperature"], json.dumps(j.get("operating_point"))))
except Exception as e:
    print("    report failed:", e)
EOF
}

BASE="--pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 2.0 --balance 1"

run v2a --seed 7  $BASE --real-weight 3.0 --cf-weight 1.0
run v2b --seed 7  $BASE --real-weight 3.0 --cf-weight 0.3
run v2c --seed 7  $BASE --real-weight 3.0 --cf-weight 0.1
run v2d --seed 7  $BASE --real-weight 3.0 --cf-weight 0.0
echo "SWEEP5_DONE" >> sweep5.log
