# SaveHub LAN Vault Secondary Backup Script
# Copies data/vault (all games, rolling history snapshots, conflicts, registry) to a secondary location
# such as OneDrive, an external drive, another local disk, or a NAS share.
#
# Usage examples:
#   # One-time incremental backup to a folder (e.g. OneDrive or D:\Backups\SaveHubVault):
#   powershell -ExecutionPolicy Bypass -File .\scripts\backup-vault.ps1 -DestDir "D:\Backups\SaveHubVault"
#
#   # Create a timestamped ZIP archive snapshot (never overwrites previous ZIP backups):
#   powershell -ExecutionPolicy Bypass -File .\scripts\backup-vault.ps1 -DestDir "D:\Backups\SaveHubZips" -ZipSnapshot -KeepSnapshots 14
#
#   # Register a daily Windows Task Scheduler job (runs at 23:30 every day without admin rights):
#   powershell -ExecutionPolicy Bypass -File .\scripts\backup-vault.ps1 -DestDir "D:\Backups\SaveHubVault" -RegisterDailyTask -TaskTime "23:30"

param(
    [Parameter(Mandatory = $false)]
    [string]$DestDir = "",

    [string]$VaultDir = "",

    [switch]$ZipSnapshot,

    [int]$KeepSnapshots = 14,

    [switch]$Mirror,

    [switch]$RegisterDailyTask,

    [string]$TaskTime = "23:30"
)

$ErrorActionPreference = "Stop"

$RepoRoot = Split-Path -Parent $PSScriptRoot
if ([string]::IsNullOrWhiteSpace($VaultDir)) {
    $VaultDir = Join-Path $RepoRoot "data\vault"
}

if (-not (Test-Path -LiteralPath $VaultDir)) {
    Write-Error "Vault directory not found: $VaultDir"
    exit 1
}

if ([string]::IsNullOrWhiteSpace($DestDir)) {
    # Auto-suggest OneDrive if available, otherwise fall back to Desktop\SaveHubVaultBackup
    if ($env:OneDrive -and (Test-Path -LiteralPath $env:OneDrive)) {
        $DestDir = Join-Path $env:OneDrive "SaveHubLAN_Backup"
    } else {
        $DestDir = Join-Path ([Environment]::GetFolderPath("MyDocuments")) "SaveHubLAN_Backup"
    }
    Write-Host "No -DestDir specified; using default destination: $DestDir" -ForegroundColor Cyan
}

if (-not (Test-Path -LiteralPath $DestDir)) {
    New-Item -ItemType Directory -Path $DestDir -Force | Out-Null
}

if ($RegisterDailyTask) {
    $taskName = "SaveHubLAN_DailyVaultBackup"
    $scriptPath = $PSCommandPath
    $argStr = "-NoProfile -WindowStyle Hidden -ExecutionPolicy Bypass -File `"$scriptPath`" -DestDir `"$DestDir`" -VaultDir `"$VaultDir`""
    if ($ZipSnapshot) {
        $argStr += " -ZipSnapshot -KeepSnapshots $KeepSnapshots"
    } elseif ($Mirror) {
        $argStr += " -Mirror"
    }

    $action = New-ScheduledTaskAction -Execute "powershell.exe" -Argument $argStr
    $trigger = New-ScheduledTaskTrigger -Daily -At $TaskTime
    $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable

    Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Settings $settings -Description "Daily secondary backup of SaveHub LAN Vault" -Force | Out-Null
    Write-Host "Registered Windows Scheduled Task '$taskName' (daily at $TaskTime -> $DestDir)." -ForegroundColor Green
}

if ($ZipSnapshot) {
    $stamp = Get-Date -Format "yyyyMMdd_HHmmss"
    $zipPath = Join-Path $DestDir "SaveHubVault_$stamp.zip"
    Write-Host "Creating Vault ZIP snapshot: $zipPath" -ForegroundColor Cyan
    Compress-Archive -Path (Join-Path $VaultDir "*") -DestinationPath $zipPath -CompressionLevel Optimal -Force
    $sizeMB = [math]::Round((Get-Item -LiteralPath $zipPath).Length / 1MB, 2)
    Write-Host "Backup complete: $zipPath ($sizeMB MB)" -ForegroundColor Green

    if ($KeepSnapshots -gt 0) {
        $old = Get-ChildItem -LiteralPath $DestDir -Filter "SaveHubVault_*.zip" |
            Sort-Object LastWriteTime -Descending |
            Select-Object -Skip $KeepSnapshots
        foreach ($f in $old) {
            Remove-Item -LiteralPath $f.FullName -Force
            Write-Host "Pruned old snapshot: $($f.Name)" -ForegroundColor DarkGray
        }
    }
    exit 0
}

# Incremental directory sync via robocopy (safe by default: /E never deletes destination files unless -Mirror is set).
$modeFlag = if ($Mirror) { "/MIR" } else { "/E" }
Write-Host "Backing up Vault ($modeFlag): $VaultDir -> $DestDir" -ForegroundColor Cyan
$rcArgs = @(
    $VaultDir,
    $DestDir,
    $modeFlag,
    "/R:2",
    "/W:2",
    "/NFL",
    "/NDL",
    "/NJH",
    "/NP",
    "/XF", ".upload-*", "*.tmp"
)
& robocopy @rcArgs
$code = $LASTEXITCODE
# Robocopy exit codes 0-7 indicate success (with varying copy/skip counts); >= 8 is an actual error.
if ($code -ge 8) {
    Write-Error "Robocopy failed with exit code $code"
    exit $code
}
Write-Host "Vault secondary backup succeeded (robocopy code=$code) -> $DestDir" -ForegroundColor Green
exit 0
