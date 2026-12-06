$ErrorActionPreference = 'Stop'
$root = 'D:\workprj\aicoder'
Set-Location $root

# Files that belong to this feature only: staged whole.
$whole = @(
  'corelib/desktop/network.go',
  'desktopd/forwardproxy.go',
  'desktopd/http.go',
  'desktopd/proxymode.go',
  'desktopd/proxymode_test.go',
  'desktopd/relayclient.go',
  'desktopd/relayclient_test.go',
  'desktopd/routechain_test.go',
  'desktopd/routeseparable_test.go',
  'guiapp/desktop_bot_hub.go',
  'guiapp/frontend/src/components/bots/BotNetworkSettingsDialog.tsx',
  'guiapp/frontend/src/components/bots/BotSettingsDialog.test.tsx',
  'guiapp/frontend/src/dev/botNetworkPreview.tsx',
  'guiapp/frontend/bot-network-preview.html',
  'guiapp/frontend/wailsjs/go/main/App.d.ts',
  'guiapp/frontend/wailsjs/go/main/App.js',
  'hub/internal/botmgmt/access.go',
  'hub/internal/botmgmt/service.go',
  'hub/internal/botmgmt/user_view.go',
  'hub/internal/botmgmt/bot_network.go',
  'hub/internal/botmgmt/bot_network_test.go',
  'hub/internal/desktoppool/pool.go',
  'hub/internal/desktoppool/proxymode.go',
  'hub/internal/desktoppool/proxymode_test.go',
  'hub/internal/desktoppool/intranet_test.go',
  'hub/internal/desktoppool/proxychain_test.go',
  'hub/internal/desktoppool/routereport_test.go',
  'hub/internal/httpapi/desktop_proxy_mode_handler.go',
  'hub/internal/httpapi/desktop_proxy_mode_handler_test.go',
  'hub/internal/httpapi/bot_network_handler.go',
  'hub/internal/httpapi/bot_network_handler_test.go'
)
git add -- $whole
if ($LASTEXITCODE -ne 0) { throw "git add failed" }

# Files another agent also changed: keep only this feature's hunks.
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
  [System.IO.File]::WriteAllLines($tmp, $patch, (New-Object System.Text.UTF8Encoding($false)))
  git apply --cached --unidiff-zero --whitespace=nowarn $tmp
  if ($LASTEXITCODE -ne 0) { throw ("apply failed for " + $path) }
  Remove-Item -LiteralPath $tmp -Force
  Write-Host ("STAGED " + $path + "  kept=" + $kept.Count + "/" + $split.Hunks.Count)
}

Stage-Hunks 'hub/internal/httpapi/router.go' { param($h) -not ($h -match 'Mobile') }
Stage-Hunks 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.tsx' { param($h) -not ($h -match '(?i)unread|is-busy|__sr|rowPhase') }
Stage-Hunks 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.test.tsx' { param($h) -not ($h -match '(?i)avatar|__chip|__fact|\u5934\u50cf|\u5f62\u72b6') }
Stage-Hunks 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css' { param($h) $h -match 'bot-net' }
Stage-Hunks 'AGENTS.md' { param($h) $h -match 'per-bot' }

Write-Host '--- staged stat ---'
git diff --cached --stat
