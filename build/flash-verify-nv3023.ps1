<#
.SYNOPSIS
    Waits for COM5, flashes the 240 (nv3023) buddy image, then runs the runtime
    verifier. Safe to leave running: it only touches the app partition.

.EXAMPLE
    pwsh -NoProfile -ExecutionPolicy Bypass -File build\flash-verify-nv3023.ps1
#>
[CmdletBinding()]
param(
    [string] $Port = "COM5",
    [int] $TimeoutSec = 3600,
    [string] $Firmware = "F:\workprj\MaClaw\buddy\firmware\build-nv3023\buddy_firmware.bin"
)

$ErrorActionPreference = "Continue"
$Root = Split-Path $PSScriptRoot -Parent
$Py = "C:\Users\ma139\.espressif\python_env\idf6.0_py3.11_env\Scripts\python.exe"
if (-not (Test-Path $Py)) { throw "idf python not found: $Py" }
if (-not (Test-Path $Firmware)) { throw "firmware not found: $Firmware" }

function Write-Log([string] $msg) {
    $line = "[{0}] {1}" -f (Get-Date -Format "HH:mm:ss"), $msg
    Write-Host $line
    Add-Content -Path (Join-Path $Root "build\buddy-t10-flash.log") -Value $line
}

function Test-PortFree {
    & $Py -c "import serial,sys; s=serial.Serial(sys.argv[1],115200,timeout=0.2); s.close()" $Port 2>&1 | Out-Null
    return ($LASTEXITCODE -eq 0)
}

Write-Log "waiting for $Port (release it in MaClaw 设置 -> 硬件 伴侣屏连接)"
$deadline = (Get-Date).AddSeconds($TimeoutSec)
while ((Get-Date) -lt $deadline) {
    if (Test-PortFree) { break }
    Start-Sleep -Seconds 5
}
if (-not (Test-PortFree)) {
    Write-Log "TIMEOUT: $Port never became free"
    exit 1
}

Write-Log "port free; flashing $Firmware"
& $Py -m esptool --chip esp32s3 -p $Port -b 460800 --before default-reset --after hard-reset `
    write-flash 0x10000 $Firmware 2>&1 | ForEach-Object { $_ } | Select-Object -Last 6 |
    ForEach-Object { Write-Log $_ }
if ($LASTEXITCODE -ne 0) {
    Write-Log "FLASH FAILED (exit $LASTEXITCODE)"
    exit 1
}
Write-Log "flash ok; verifying runtime"

Start-Sleep -Seconds 3
& $Py (Join-Path $Root "build\verify_t7.py") $Port 2>&1 | ForEach-Object { Write-Log $_ }
if ($LASTEXITCODE -ne 0) {
    Write-Log "VERIFY FAILED (exit $LASTEXITCODE)"
    exit 1
}
Write-Log "DONE: flash + verify ok"
exit 0
