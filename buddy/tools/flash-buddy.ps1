<#
.SYNOPSIS
    Backs up the current app partition and flashes the MaClaw Buddy firmware.

.DESCRIPTION
    Only the factory app partition at 0x10000 is written, so NVS and the
    storage partition (meeting recordings, weather cache, pairing data) are
    left untouched. The previous app image is saved first; use
    restore-voice-firmware.ps1 with that file to switch back.

    The serial port is exclusive on Windows: stop the MaClaw GUI (or disable
    the companion link in Settings > 硬件) before running this script.

.EXAMPLE
    .\flash-buddy.ps1 -Port COM3

.EXAMPLE
    .\flash-buddy.ps1 -Port COM3 -NoBackup -Firmware ..\firmware\build\buddy_firmware.bin

.EXAMPLE
    # 240 module: the profile guard refuses the round build instead of a black screen
    .\flash-buddy.ps1 -Port COM5 -NoBackup -ExpectPanel nv3023-240 `
        -Firmware ..\firmware\build-nv3023\buddy_firmware.bin
#>
[CmdletBinding()]
param(
    [string] $Port = "COM3",
    [string] $Firmware = "",
    [string] $Esptool = "python",
    # Panel profile the board is expected to run. Empty means "whatever the
    # image says". A mismatch is refused, never written.
    [string] $ExpectPanel = "",
    # Validate the image (size + panel profile) and stop. Lets a caller reject a
    # wrong build before it starts waiting for the serial port.
    [switch] $CheckOnly,
    [switch] $NoBackup
)

$ErrorActionPreference = "Stop"

# $PSScriptRoot can be empty under some PowerShell hosts; fall back to the
# command path so relative defaults still resolve.
$ScriptDir = if ($PSScriptRoot) { $PSScriptRoot } else { Split-Path -Parent $MyInvocation.MyCommand.Path }
if (-not $Firmware) {
    $Firmware = Join-Path $ScriptDir "..\firmware\build\buddy_firmware.bin"
}

$AppOffset = "0x10000"
$AppSizeBytes = 0x3a0000

if (-not (Test-Path $Firmware)) {
    throw "firmware not found: $Firmware (build it with firmware\build.cmd -B build build)"
}

$firmwareItem = Get-Item $Firmware
if ($firmwareItem.Length -ge $AppSizeBytes) {
    throw ("firmware {0} bytes does not fit the {1} byte app partition" -f $firmwareItem.Length, $AppSizeBytes)
}

# Which panel profile is this image built for? Both ids are string constants in
# buddy_display_panel_id(), so the answer is in the image. Flashing the round
# ST77916 profile to the 240 NV3023 module leaves the glass black: the round
# profile drives backlight GPIO41, the module's backlight is GPIO13, so nothing
# ever lights the panel while the protocol still answers. That mistake has been
# made twice, so it is now a check instead of a note.
$bytes = [System.IO.File]::ReadAllBytes($Firmware)
$latin = [System.Text.Encoding]::GetEncoding(28591).GetString($bytes)
$has240 = $latin.Contains("nv3023-240")
$has360 = $latin.Contains("st77916-360")
if ($has240 -eq $has360) {
    throw "cannot tell the panel profile of $Firmware (nv3023-240=$has240 st77916-360=$has360); refusing to flash an unidentified image"
}
$panel = if ($has240) { "nv3023-240" } else { "st77916-360" }
if ($ExpectPanel -and $ExpectPanel -ne $panel) {
    throw "firmware $Firmware is built for $panel but this board needs $ExpectPanel; build the matching profile (buddy\tools\build-profiles.ps1) instead of flashing a black screen"
}
Write-Host "[buddy] panel profile $panel"
if ($CheckOnly) {
    Write-Host "[buddy] image check passed; not flashing (-CheckOnly)"
    exit 0
}

$device = Get-PnpDevice -PresentOnly -ErrorAction SilentlyContinue |
    Where-Object { $_.InstanceId -match "VID_303A&PID_1001" -and $_.FriendlyName -match [regex]::Escape("($Port)") }
if (-not $device) {
    throw "no Espressif USB-Serial/JTAG device on $Port; check the cable and the port name"
}

$sha = (Get-FileHash -Algorithm SHA256 $Firmware).Hash
Write-Host ("[buddy] firmware {0} bytes sha256={1}" -f $firmwareItem.Length, $sha.ToLowerInvariant())

if (-not $NoBackup) {
    $backupDir = Join-Path $ScriptDir "backup"
    New-Item -ItemType Directory -Force -Path $backupDir | Out-Null
    $backup = Join-Path $backupDir ("voice-app-" + (Get-Date -Format "yyyyMMdd-HHmmss") + ".bin")
    Write-Host "[buddy] backing up app partition to $backup"
    # This board's USB-Serial/JTAG link wedges after ~100-450 KiB of continuous
    # reads, and a wedged session cannot be recovered in-process. The session
    # helper therefore reads a bounded batch per process, leaves the stub alive,
    # and resumes from the output size; loop it until the partition is complete.
    $sessionHelper = Join-Path $ScriptDir "backup_app_session.py"
    $round = 0
    while ($round -lt 60) {
        & $Esptool $sessionHelper --port $Port --out $backup
        $size = if (Test-Path $backup) { (Get-Item $backup).Length } else { 0 }
        if ($size -eq $AppSizeBytes) { break }
        if ($size -gt $AppSizeBytes) { throw "backup grew past the partition size" }
        $round++
        if ($LASTEXITCODE -ne 0) {
            Start-Sleep -Seconds 15
        } else {
            Start-Sleep -Seconds 1
        }
    }
    if (-not (Test-Path $backup) -or (Get-Item $backup).Length -ne $AppSizeBytes) {
        throw "app partition backup did not complete; refusing to flash"
    }
    Write-Host "[buddy] backup ok ($AppSizeBytes bytes)"
}

Write-Host "[buddy] flashing buddy app at $AppOffset"
$flashed = $false
for ($attempt = 1; $attempt -le 3; $attempt++) {
    & $Esptool -m esptool --chip esp32s3 -p $Port -b 460800 --before default-reset --after hard-reset `
        write-flash $AppOffset $Firmware
    if ($LASTEXITCODE -eq 0) {
        $flashed = $true
        break
    }
    Write-Warning "[buddy] flash attempt $attempt failed; retrying"
    Start-Sleep -Seconds 2
}
if (-not $flashed) { throw "flash failed after 3 attempts" }

Write-Host "[buddy] done. Start the MaClaw GUI (or buddy-host) to connect."
