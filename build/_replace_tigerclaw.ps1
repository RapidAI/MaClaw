$ErrorActionPreference = 'Stop'
$src = 'F:\workprj\MaClaw\dist\TigerClaw_amd64.exe'
$dst = 'C:\Program Files\QianXin\TigerClaw\TigerClaw.exe'
Stop-Process -Name TigerClaw -Force -ErrorAction SilentlyContinue
Start-Sleep -Seconds 3
Copy-Item -Path $src -Destination $dst -Force
Start-Process $dst
