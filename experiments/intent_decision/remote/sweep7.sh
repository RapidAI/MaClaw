#!/bin/bash
# Sweep 7: the state parts with their own learning rates.
#
# The probe's logits are an order of magnitude larger than the correction
# it has to cancel, and the fine-tune is short, so one shared rate left
# the gate stuck near zero: the model learned the words, not the state.
cd /home/znsoft/id_data/experiments/intent_decision
PY=/home/znsoft/venvs/intent/bin/python

run() {
  tag=$1; shift
  echo "=== $tag : $@" >> sweep7.log
  $PY train_decision_head.py --device cuda \
    --report artifacts/report_$tag.json \
    --out artifacts/head_$tag.json \
    --parity artifacts/parity_$tag.json \
    "$@" > artifacts/log_$tag.txt 2>&1
  echo "--- $tag exit=$?" >> sweep7.log
  $PY - <<'EOF' >> sweep7.log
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

BASE="--pretrain-epochs 60 --state-epochs 40 --finetune-epochs 120 --hidden 32 --synth-mix 2.0 --balance 1"

run v4a --seed 7  $BASE --real-weight 3.0 --cf-weight 0.3 --gate-lr 0.01 --corr-lr 0.003
run v4b --seed 7  $BASE --real-weight 3.0 --cf-weight 0.1 --gate-lr 0.01 --corr-lr 0.003
run v4c --seed 7  $BASE --real-weight 3.0 --cf-weight 0.3 --gate-lr 0.03 --corr-lr 0.01
run v4d --seed 7  $BASE --real-weight 10.0 --cf-weight 0.3 --gate-lr 0.01 --corr-lr 0.003
run v4e --seed 13 $BASE --real-weight 3.0 --cf-weight 0.3 --gate-lr 0.01 --corr-lr 0.003
run v4f --seed 21 $BASE --real-weight 3.0 --cf-weight 0.3 --gate-lr 0.01 --corr-lr 0.003
echo "SWEEP7_DONE" >> sweep7.log
