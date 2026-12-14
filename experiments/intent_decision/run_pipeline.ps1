# End-to-end pipeline for the local intake decision model.
#
# 1. pull the teacher corpus off the DGX Spark
# 2. rebuild the dataset (real + teacher + ported) and embed it with the
#    PRODUCTION encoder (the Go dumper, same GGUF the runtime uses)
# 3. train on the DGX Spark GPU
# 4. pull the head back and install it where the runtime looks for it
#
# Run from the repo root:
#   powershell -ExecutionPolicy Bypass -File experiments\intent_decision\run_pipeline.ps1

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $PSScriptRoot))
$data = Join-Path $PSScriptRoot "data"
$art = Join-Path $PSScriptRoot "artifacts"
$putty = Join-Path $root "tools\putty"
$plink = Join-Path $putty "PLINK.EXE"
$pscp = Join-Path $putty "PSCP.EXE"
$hostKey = "ssh-ed25519 255 SHA256:NiRPe375RNf/FAuB87kcqGO/eEa2vDyJHJoFZ/0iM/g"
$dgx = "znsoft@192.168.1.201"
$dgxRoot = "/home/znsoft/id_data"
$model = Join-Path $env:USERPROFILE ".maclaw\models\Qwen3-Embedding-0.6B-Q8_0.gguf"

function Invoke-DGX([string]$cmd) {
    & $plink -batch -hostkey $hostKey -ssh -pw $env:MACLAW_DGX_PASSWORD $dgx $cmd
    if ($LASTEXITCODE -ne 0) { throw "dgx command failed: $cmd" }
}

if (-not $env:MACLAW_DGX_PASSWORD) {
    throw "set MACLAW_DGX_PASSWORD first"
}

Write-Host "== 1. pull the teacher corpus"
if (-not (Test-Path (Join-Path $data "synth2.jsonl"))) {
    & $pscp -batch -hostkey $hostKey -pw $env:MACLAW_DGX_PASSWORD "$dgx`:$dgxRoot/synth2.jsonl" $data
    if ($LASTEXITCODE -ne 0) { throw "no teacher corpus on the dgx spark" }
} else {
    Write-Host "   using the corpus already in data\"
}

Write-Host "== 2. rebuild the dataset"
python (Join-Path $PSScriptRoot "build_dataset.py") texts
python (Join-Path $PSScriptRoot "build_dataset.py") instances
python (Join-Path $PSScriptRoot "build_dataset.py") prev

Write-Host "== 3. embed with the production encoder"
# The dumper lives in its own directory: .tmp is shared with other work.
$dump = Join-Path $PSScriptRoot "bin\intentdump.exe"
Push-Location $root
go build -o $dump ./corelib/intent/cmd/intentdump
Pop-Location
& $dump -model $model -in (Join-Path $data "utt_texts.jsonl") -out (Join-Path $data "utt_vecs.jsonl") -role classification -batch 8
& $dump -model $model -in (Join-Path $data "prev_texts.jsonl") -out (Join-Path $data "utt_vecs_none.jsonl") -role none -batch 8
& $dump -model $model -in (Join-Path $data "task_texts.jsonl") -out (Join-Path $data "task_vecs.jsonl") -role none -batch 8
& $dump -model $model -in (Join-Path $data "fixed_texts.jsonl") -out (Join-Path $data "fixed_vecs.jsonl") -role classification -batch 8

Write-Host "== 4. train on the dgx spark"
& $pscp -batch -hostkey $hostKey -pw $env:MACLAW_DGX_PASSWORD (Join-Path $PSScriptRoot "train_decision_head.py") "$dgx`:$dgxRoot/experiments/intent_decision/"
& $pscp -batch -hostkey $hostKey -pw $env:MACLAW_DGX_PASSWORD (Join-Path $data "instances.jsonl") (Join-Path $data "utt_vecs.jsonl") (Join-Path $data "utt_vecs_none.jsonl") (Join-Path $data "task_vecs.jsonl") (Join-Path $data "fixed_texts.jsonl") (Join-Path $data "fixed_vecs.jsonl") "$dgx`:$dgxRoot/experiments/intent_decision/data/"
Invoke-DGX "cd $dgxRoot/experiments/intent_decision && ~/venvs/intent/bin/python train_decision_head.py --device cuda --pretrain-epochs 60 --state-epochs 40 --finetune-epochs 60"

Write-Host "== 5. pull the head back and install it"
& $pscp -batch -hostkey $hostKey -pw $env:MACLAW_DGX_PASSWORD "$dgx`:$dgxRoot/experiments/intent_decision/artifacts/decision_head.json" $art
& $pscp -batch -hostkey $hostKey -pw $env:MACLAW_DGX_PASSWORD "$dgx`:$dgxRoot/experiments/intent_decision/artifacts/train_report.json" $art
& $pscp -batch -hostkey $hostKey -pw $env:MACLAW_DGX_PASSWORD "$dgx`:$dgxRoot/experiments/intent_decision/artifacts/parity.json" $art

$headDir = Join-Path $env:USERPROFILE ".maclaw\models\intent_heads"
New-Item -ItemType Directory -Force -Path $headDir | Out-Null
Copy-Item (Join-Path $art "decision_head.json") (Join-Path $headDir "decision_head.json") -Force
Write-Host "installed $headDir\decision_head.json"

Write-Host "== 6. parity check between the trainer and the Go runtime"
New-Item -ItemType Directory -Force -Path (Join-Path $root "corelib\intent\decision\testdata") | Out-Null
Copy-Item (Join-Path $art "parity.json") (Join-Path $root "corelib\intent\decision\testdata\parity.json") -Force
Copy-Item (Join-Path $art "decision_head.json") (Join-Path $root "corelib\intent\decision\testdata\decision_head.json") -Force
Push-Location $root
go test ./corelib/intent/decision/ -count=1
Pop-Location
