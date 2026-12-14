#!/bin/bash
# Fourth sweep: the enlarged teacher corpus, and how much the real rows
# weigh in the fine-tune.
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
op=r.get("operating_point",{})
print("  act=%.4f fixed=%.4f ablated=%.4f clear=%.4f temp=%.2f tau=%.2f cov=%.2f acc=%.3f" % (r["act_acc"], r["fixed_acc"], r["ablated_acc"], r.get("clear_acc",0), r["temperature"], op.get("tau",0), op.get("coverage",0), op.get("accepted_acc",0)))
EOF
}

run big_rw3  --seed 7 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 2.0 --real-weight 3.0
run big_rw1  --seed 7 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 2.0 --real-weight 1.0
run big_rw6  --seed 7 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 2.0 --real-weight 6.0
run big_m1   --seed 7 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 1.0 --real-weight 3.0
run big_m4   --seed 7 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 4.0 --real-weight 3.0
run big_rw3s13 --seed 13 --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60 --hidden 32 --synth-mix 2.0 --real-weight 3.0
echo "sweep4 done"
