$ErrorActionPreference = 'Stop'
Set-Location 'D:\workprj\aicoder'

function Split-Hunks($lines) {
  $header = @()
  $hunks = @()
  $current = $null
  foreach ($line in $lines) {
    if ($line -match '^@@') {
      if ($null -ne $current) { $hunks += ,$current }
      $current = @($line)
      continue
    }
    if ($null -eq $current) { $header += $line } else { $current += $line }
  }
  if ($null -ne $current) { $hunks += ,$current }
  return @{ Header = $header; Hunks = $hunks }
}

function Stage-Hunks($path, [scriptblock]$keep) {
  $raw = git diff -U0 -- $path
  if ($LASTEXITCODE -ne 0 -or -not $raw) { throw "no diff for $path" }
  $split = Split-Hunks $raw
  $kept = @()
  foreach ($h in $split.Hunks) {
    if (& $keep ($h -join "`n")) { $kept += ,$h }
  }
  if ($kept.Count -eq 0) { Write-Host ("SKIP (nothing kept) " + $path); return }
  $patch = @()
  $patch += $split.Header
  foreach ($h in $kept) { $patch += $h }
  $tmp = Join-Path $env:TEMP ('stage_' + [System.IO.Path]::GetRandomFileName() + '.patch')
  $text = ($patch -join "`n") + "`n"
  [System.IO.File]::WriteAllText($tmp, $text, (New-Object System.Text.UTF8Encoding($false)))
  git apply --cached --unidiff-zero --whitespace=nowarn $tmp
  if ($LASTEXITCODE -ne 0) { throw ("apply failed for " + $path) }
  Write-Host ("STAGED " + $path + "  kept=" + $kept.Count + "/" + $split.Hunks.Count)
}

Stage-Hunks 'hub/internal/httpapi/router.go' { param($h) -not ($h -match 'Mobile') }
Stage-Hunks 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.tsx' { param($h) -not ($h -match '(?i)unread|is-busy|__sr|rowPhase') }
Stage-Hunks 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.test.tsx' { param($h) -not ($h -match '(?i)avatar|__chip|__fact') }
Stage-Hunks 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css' { param($h) $h -match 'bot-net' }
Stage-Hunks 'AGENTS.md' { param($h) $h -match 'per-bot' }

Write-Host '--- staged stat ---'
git diff --cached --stat
