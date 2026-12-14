#!/bin/bash
# Hyperparameter sweep for the decision head on the DGX Spark.
# Every run writes its own report and head, so the best one can be picked
# without overwriting the others.
set -u
cd /home/znsoft/id_data/experiments/intent_decision || exit 1
PY=~/venvs/intent/bin/python

run() {
  local tag="$1"; shift
  echo "=== $tag : $*"
  $PY train_decision_head.py --device cuda \
      --report "artifacts/report_$tag.json" \
      --out "artifacts/head_$tag.json" \
      --parity "artifacts/parity_$tag.json" \
      "$@" > "artifacts/log_$tag.txt" 2>&1
  echo "--- $tag done: $?"
  $PY - "artifacts/report_$tag.json" <<'EOF'
import json,sys
r=json.load(open(sys.argv[1]))
print("  slot=%.4f act=%.4f fixed=%.4f ablated=%.4f temp=%.2f" % (r["slot_acc"], r["act_acc"], r["fixed_acc"], r["ablated_acc"], r["temperature"]))
EOF
}

run base   --pretrain-epochs 60  --state-epochs 40  --finetune-epochs 60  --hidden 32 --synth-mix 1.0
run long   --pretrain-epochs 150 --state-epochs 80  --finetune-epochs 120 --hidden 32 --synth-mix 1.0
run wide   --pretrain-epochs 60  --state-epochs 40  --finetune-epochs 120 --hidden 64 --synth-mix 1.0
run mix2   --pretrain-epochs 60  --state-epochs 40  --finetune-epochs 60  --hidden 32 --synth-mix 2.0
run noprtl --pretrain-epochs 0   --state-epochs 40  --finetune-epochs 60  --hidden 32 --synth-mix 1.0
echo "sweep done"
