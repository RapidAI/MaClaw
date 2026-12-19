[CmdletBinding()]
param(
    [string]$OutFile = 'docs/benchmarks/hub-hubcenter-local-benchmark.txt',
    [int]$Count = 3,
    [string]$BenchTime = '1s',
    [string]$Filter = '.',
    [switch]$IncludeSqlitex
)

$ErrorActionPreference = 'Stop'
$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
if ([System.IO.Path]::IsPathRooted($OutFile)) { $outPath = $OutFile } else { $outPath = Join-Path $repoRoot $OutFile }
$outDir = Split-Path -Parent $outPath
if ($outDir -and -not (Test-Path -LiteralPath $outDir)) {
    New-Item -ItemType Directory -Path $outDir -Force | Out-Null
}
$packages = @('./hub/internal/store/sqlite/', './hubcenter/internal/store/sqlite/')
if ($IncludeSqlitex) {
    $packages += './corelib/sqlitex/'
}
$lines = New-Object System.Collections.Generic.List[string]
$lines.Add("# Hub / HubCenter benchmark capture (go test -count=$Count -benchtime=$BenchTime -bench $Filter)")
Push-Location -LiteralPath $repoRoot
try {
    foreach ($pkg in $packages) {
        $lines.Add("")
        $lines.Add("# package: $pkg")
        $prev = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        $output = & go test "-count=$Count" -run '^$' -bench $Filter -benchmem "-benchtime=$BenchTime" $pkg 2>&1
        $code = $LASTEXITCODE
        $ErrorActionPreference = $prev
        foreach ($line in $output) {
            $lines.Add([string]$line)
        }
        if ($code -ne 0) {
            throw "go test failed for $pkg (exit $code)"
        }
    }
} finally {
    Pop-Location
}
$encoding = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllLines($outPath, $lines, $encoding)
Write-Host "Wrote $outPath"
