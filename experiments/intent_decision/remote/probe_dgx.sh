#!/bin/bash
echo "=== listening ports ==="
ss -ltnp 2>/dev/null | head -24
echo "=== vllm cmdline ==="
ps -eo pid,args | grep -i "[v]llm" | head -4
echo "=== try common vllm ports ==="
for p in 8000 8080 8001 30000 1234 9000 8002; do
  code=$(timeout 4 curl -s -o /dev/null -w "%{http_code}" http://127.0.0.1:$p/v1/models 2>/dev/null)
  echo "port $p -> $code"
done
echo "=== torch venv ==="
ls ~/venvs/intent/bin/python 2>/dev/null && ~/venvs/intent/bin/python -c "import torch;print(torch.__version__, torch.cuda.is_available())" 2>&1 | tail -2
