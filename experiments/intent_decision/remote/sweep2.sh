#!/bin/bash
# Second sweep: how much corpus to mix into the real-row fine-tune.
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

run mix4   --pretrain-epochs 60  --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 4.0
run mix8   --pretrain-epochs 60  --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 8.0
run mix4s  --pretrain-epochs 60  --state-epochs 80 --finetune-epochs 60 --hidden 32 --synth-mix 4.0
run mix4p  --pretrain-epochs 120 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 4.0
run mix2f  --pretrain-epochs 60  --state-epochs 40 --finetune-epochs 30 --hidden 32 --synth-mix 2.0
echo "sweep2 done"
