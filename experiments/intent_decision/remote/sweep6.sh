#!/bin/bash
# Sweep 6: the state gate.
#
# The gate is one offset per action and per running-state, so the head can
# say "with a task running, a fresh order is not on the table" in a form
# the gradient can find. --cf-weight still decides how hard the
# counterfactual rows (a fresh order while a task is running) push back.
cd /home/znsoft/id_data/experiments/intent_decision
PY=/home/znsoft/venvs/intent/bin/python

run() {
  tag=$1; shift
  echo "=== $tag : $@" >> sweep6.log
  $PY train_decision_head.py --device cuda \
    --report artifacts/report_$tag.json \
    --out artifacts/head_$tag.json \
    --parity artifacts/parity_$tag.json \
    "$@" > artifacts/log_$tag.txt 2>&1
  echo "--- $tag exit=$?" >> sweep6.log
  $PY - <<'EOF' >> sweep6.log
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

run v3a --seed 7  $BASE --real-weight 3.0 --cf-weight 1.0
run v3b --seed 7  $BASE --real-weight 3.0 --cf-weight 0.3
run v3c --seed 7  $BASE --real-weight 3.0 --cf-weight 0.1
run v3d --seed 7  $BASE --real-weight 3.0 --cf-weight 0.0
run v3e --seed 13 $BASE --real-weight 3.0 --cf-weight 0.1
run v3f --seed 21 $BASE --real-weight 3.0 --cf-weight 0.1
echo "SWEEP6_DONE" >> sweep6.log
