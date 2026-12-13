#!/bin/bash
# Sweep 10: the final comparison.
#
# Axes:
#   --cf-weight      how hard the counterfactuals push against the state gate
#   --gate-lr/--corr-lr   0 means "share the probe's rate" (the gate stays
#                    near zero and the state has to come through the MLP)
#   --real-weight    how much the 139 real rows weigh in the fine-tune
#   seeds 7/13/21    the same config three times, because one row is 0.72
#                    points and a single run cannot pick a winner
cd /home/znsoft/id_data/experiments/intent_decision
PY=/home/znsoft/venvs/intent/bin/python

run() {
  tag=$1; shift
  echo "=== $tag : $@" >> sweep10.log
  $PY train_decision_head.py --device cuda \
    --report artifacts/report_$tag.json \
    --out artifacts/head_$tag.json \
    --parity artifacts/parity_$tag.json \
    "$@" > artifacts/log_$tag.txt 2>&1
  echo "--- $tag exit=$?" >> sweep10.log
  $PY - <<'EOF' >> sweep10.log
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

BASE="--pretrain-epochs 60 --state-epochs 40 --hidden 32 --synth-mix 2.0 --balance 1"

run w1 --seed 7  $BASE --finetune-epochs 60  --real-weight 3.0  --cf-weight 0.3 --gate-lr 0 --corr-lr 0
run w2 --seed 7  $BASE --finetune-epochs 60  --real-weight 3.0  --cf-weight 0.1 --gate-lr 0 --corr-lr 0
run w3 --seed 7  $BASE --finetune-epochs 120 --real-weight 3.0  --cf-weight 0.1 --gate-lr 0.1 --corr-lr 0.03
run w4 --seed 7  $BASE --finetune-epochs 60  --real-weight 10.0 --cf-weight 0.3 --gate-lr 0 --corr-lr 0
run w5 --seed 13 $BASE --finetune-epochs 60  --real-weight 3.0  --cf-weight 0.3 --gate-lr 0 --corr-lr 0
run w6 --seed 21 $BASE --finetune-epochs 60  --real-weight 3.0  --cf-weight 0.3 --gate-lr 0 --corr-lr 0
echo "SWEEP10_DONE" >> sweep10.log
