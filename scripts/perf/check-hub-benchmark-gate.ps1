[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$Baseline,
    [Parameter(Mandatory = $true)][string]$Current,
    [string]$Thresholds = '',
    [string]$Report = '',
    [switch]$AllowMissing,
    [switch]$Json,
    [switch]$UseBenchstat,
    [string]$Benchstat = '',
    [string]$BenchstatVersion = 'v0.0.0-20261209194708-331cfee220ce',
    [double]$Alpha = 0.05
)

$ErrorActionPreference = 'Stop'
$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
function Resolve-RepoPath([string]$PathValue) {
    if ([string]::IsNullOrWhiteSpace($PathValue)) { return '' }
    if ([System.IO.Path]::IsPathRooted($PathValue)) { return $PathValue }
    return (Join-Path $repoRoot $PathValue)
}
$baseFull = Resolve-RepoPath $Baseline
$curFull = Resolve-RepoPath $Current
$goArgs = @('run', './tools/hubperf', 'benchgate', '-baseline', $baseFull, '-current', $curFull)
if (-not [string]::IsNullOrWhiteSpace($Thresholds)) {
    $goArgs += @('-thresholds', (Resolve-RepoPath $Thresholds))
}
if (-not [string]::IsNullOrWhiteSpace($Report)) {
    $goArgs += @('-report', (Resolve-RepoPath $Report))
}
if ($AllowMissing) { $goArgs += '-allow-missing' }
if ($Json) { $goArgs += '-json' }
$benchstatCsv = ''
if ($UseBenchstat) {
    $benchstatCsv = Join-Path ([System.IO.Path]::GetTempPath()) ('hubperf-benchstat-' + [guid]::NewGuid().ToString('N') + '.csv')
    $alphaText = $Alpha.ToString([System.Globalization.CultureInfo]::InvariantCulture)
    $prevPref = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        if (-not [string]::IsNullOrWhiteSpace($Benchstat)) {
            & $Benchstat -format csv -alpha $alphaText $baseFull $curFull 2>$null | Set-Content -LiteralPath $benchstatCsv -Encoding ASCII
        } else {
            & go run ('golang.org/x/perf/cmd/benchstat@' + $BenchstatVersion) -format csv -alpha $alphaText $baseFull $curFull 2>$null | Set-Content -LiteralPath $benchstatCsv -Encoding ASCII
        }
        $bsExit = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $prevPref
    }
    if ($bsExit -ne 0) {
        Remove-Item -LiteralPath $benchstatCsv -Force -ErrorAction SilentlyContinue
        throw "benchstat failed (exit $bsExit)"
    }
    if (-not (Test-Path -LiteralPath $benchstatCsv) -or (Get-Item -LiteralPath $benchstatCsv).Length -eq 0) {
        Remove-Item -LiteralPath $benchstatCsv -Force -ErrorAction SilentlyContinue
        throw 'benchstat produced no CSV output'
    }
    $goArgs += @('-benchstat-csv', $benchstatCsv)
}
Push-Location -LiteralPath $repoRoot
try {
    & go @goArgs
    $code = $LASTEXITCODE
} finally {
    Pop-Location
    if (-not [string]::IsNullOrWhiteSpace($benchstatCsv)) { Remove-Item -LiteralPath $benchstatCsv -Force -ErrorAction SilentlyContinue }
}
exit $code
