# Install a trained decision head and check it against the Go runtime.
#
#   powershell -ExecutionPolicy Bypass -File experiments\intent_decision\install_head.ps1 -Tag base
#
# The tag is the sweep tag under artifacts/ on the DGX Spark (the sweep
# writes head_<tag>.json, report_<tag>.json and parity_<tag>.json).

param([string]$Tag = "base", [string]$DgxHost = "192.168.1.201")

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $PSScriptRoot))
$art = Join-Path $PSScriptRoot "artifacts"
$putty = Join-Path $root "tools\putty"
$plink = Join-Path $putty "PLINK.EXE"
$pscp = Join-Path $putty "PSCP.EXE"
# The two dgx sparks have different host keys.
$hostKeys = @{
    "192.168.1.201" = "ssh-ed25519 255 SHA256:NiRPe375RNf/FAuB87kcqGO/eEa2vDyJHJoFZ/0iM/g"
    "192.168.1.202" = "ssh-ed25519 255 SHA256:Z6EAfb/G3QB8BeEBXVExWgNGaUDeToRt+y/icdxhpXs"
}
if (-not $hostKeys.ContainsKey($DgxHost)) { throw "unknown dgx spark: $DgxHost" }
$hostKey = $hostKeys[$DgxHost]
$dgx = "znsoft@$DgxHost"
$dgxRoot = "/home/znsoft/id_data/experiments/intent_decision"

if (-not $env:MACLAW_DGX_PASSWORD) { throw "set MACLAW_DGX_PASSWORD first" }

Write-Host "== pull the $Tag head off the dgx spark"
foreach ($f in @("head_$Tag.json", "report_$Tag.json", "parity_$Tag.json")) {
    & $pscp -batch -hostkey $hostKey -pw $env:MACLAW_DGX_PASSWORD "$dgx`:$dgxRoot/artifacts/$f" $art
    if ($LASTEXITCODE -ne 0) { throw "cannot pull $f" }
}

Write-Host "== install it where the runtime looks for it"
$headDir = Join-Path $env:USERPROFILE ".maclaw\models\intent_heads"
New-Item -ItemType Directory -Force -Path $headDir | Out-Null
Copy-Item (Join-Path $art "head_$Tag.json") (Join-Path $headDir "decision_head.json") -Force
Write-Host "   installed $headDir\decision_head.json"

Write-Host "== parity fixture for the Go runtime"
$td = Join-Path $root "corelib\intent\decision\testdata"
New-Item -ItemType Directory -Force -Path $td | Out-Null
Copy-Item (Join-Path $art "parity_$Tag.json") (Join-Path $td "parity.json") -Force
Copy-Item (Join-Path $art "head_$Tag.json") (Join-Path $td "decision_head.json") -Force

Write-Host "== the Go runtime must reproduce the trainer"
Push-Location $root
go test ./corelib/intent/decision/ -count=1 -v -run ShippedHead
$code = $LASTEXITCODE
Pop-Location
if ($code -ne 0) { throw "the parity check failed" }

Write-Host "== the decision package and the intake seam"
Push-Location $root
go test ./corelib/intent/decision/ ./corelib/agentservice/ -count=1 -run "ShippedHead|Decide|Candidate|VectorCache|LocalDecider|LocalAnswer|NoLocalDecider"
$code = $LASTEXITCODE
Pop-Location
if ($code -ne 0) { throw "the tests failed" }
Write-Host "done"
