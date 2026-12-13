# One shot: pull the teacher corpora, rebuild, embed, train, ship.
#
#   powershell -ExecutionPolicy Bypass -File experiments\intent_decision\run_final.ps1
#
# Every step is the same one the pipeline scripts do; this one just runs
# them in order with the corpora that are actually on the dgx spark.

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

if (-not $env:MACLAW_DGX_PASSWORD) { throw "set MACLAW_DGX_PASSWORD first" }

Write-Host "== 1. pull the teacher corpora"
foreach ($f in @("synth3.jsonl", "synth4.jsonl")) {
    & $pscp -batch -hostkey $hostKey -pw $env:MACLAW_DGX_PASSWORD "$dgx`:$dgxRoot/$f" $data
    if ($LASTEXITCODE -ne 0) { throw "cannot pull $f" }
}

Write-Host "== 2. merge them into the corpus the builder reads"
python (Join-Path $PSScriptRoot "remote\merge_synth.py")
Copy-Item (Join-Path $data "synth_merged.jsonl") (Join-Path $data "synth.jsonl") -Force

Write-Host "== 3. rebuild the dataset"
python (Join-Path $PSScriptRoot "build_dataset.py") texts
python (Join-Path $PSScriptRoot "build_dataset.py") instances
python (Join-Path $PSScriptRoot "build_dataset.py") prev

Write-Host "== 4. embed with the production encoder"
$dump = Join-Path $PSScriptRoot "bin\intentdump.exe"
Push-Location $root
go build -o $dump ./corelib/intent/cmd/intentdump
Pop-Location
& $dump -model $model -in (Join-Path $data "utt_texts.jsonl") -out (Join-Path $data "utt_vecs.jsonl") -role classification -batch 8
& $dump -model $model -in (Join-Path $data "prev_texts.jsonl") -out (Join-Path $data "utt_vecs_none.jsonl") -role none -batch 8
& $dump -model $model -in (Join-Path $data "task_texts.jsonl") -out (Join-Path $data "task_vecs.jsonl") -role none -batch 8

Write-Host "== 5. train on the dgx spark"
& $pscp -batch -hostkey $hostKey -pw $env:MACLAW_DGX_PASSWORD (Join-Path $PSScriptRoot "train_decision_head.py") "$dgx`:$dgxRoot/experiments/intent_decision/"
& $pscp -batch -hostkey $hostKey -pw $env:MACLAW_DGX_PASSWORD (Join-Path $data "instances.jsonl") (Join-Path $data "utt_vecs.jsonl") (Join-Path $data "utt_vecs_none.jsonl") (Join-Path $data "task_vecs.jsonl") (Join-Path $data "fixed_texts.jsonl") (Join-Path $data "fixed_vecs.jsonl") "$dgx`:$dgxRoot/experiments/intent_decision/data/"
