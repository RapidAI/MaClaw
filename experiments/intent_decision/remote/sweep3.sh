#!/bin/bash
# Third sweep: the same configs under different seeds.
# A 139-row evaluation moves by 0.7 points per row, so a single run
# cannot separate 0.81 from 0.83. The pick has to survive a seed change.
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

run mix2s13 --seed 13 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 2.0
run mix2s21 --seed 21 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 2.0
run mix8s13 --seed 13 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 8.0
run mix8s21 --seed 21 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 8.0
run bases13 --seed 13 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 1.0
run bases21 --seed 21 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 1.0
echo "sweep3 done"
