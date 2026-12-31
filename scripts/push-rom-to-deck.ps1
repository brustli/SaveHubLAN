# SaveHub LAN - Push Switch ROMs from Windows PC to Steam Deck over LAN SSH/SCP
#
# Uses the configured passwordless SSH key (data\ssh\id_ed25519_deck) to upload .xci/.nsp ROMs
# straight into your Steam Deck's SRM ROM directory (/home/deck/Applications/switchgames/).
#
# Usage examples:
#   # Upload a single game (base game or merged XCI such as 1G+1U):
#   powershell -ExecutionPolicy Bypass -File .\scripts\push-rom-to-deck.ps1 -Path ".\sdtempdata\大神绝景版*.xci"
#
#   # Upload multiple games at once:
#   powershell -ExecutionPolicy Bypass -File .\scripts\push-rom-to-deck.ps1 -Path ".\sdtempdata\*.xci"
#
#   # Upload a standalone Update or DLC .nsp (goes to ~/Downloads/switch_updates so SRM won't create duplicate cards):
#   powershell -ExecutionPolicy Bypass -File .\scripts\push-rom-to-deck.ps1 -Path "D:\Switch\game_update.nsp" -UpdateOrDLC

param(
    [Parameter(Mandatory = $true, Position = 0)]
    [string[]]$Path,

    [string]$DeckHost = "steamdeck.local",

    [string]$DeckUser = "deck",

    [string]$KeyPath = "",

    [string]$RemoteDir = "/home/deck/Applications/switchgames",

    [switch]$UpdateOrDLC,

    [switch]$Force
)

$ErrorActionPreference = "Stop"

$RepoRoot = Split-Path -Parent $PSScriptRoot
if ([string]::IsNullOrWhiteSpace($KeyPath)) {
    $KeyPath = Join-Path $RepoRoot "data\ssh\id_ed25519_deck"
}
if (-not (Test-Path -LiteralPath $KeyPath)) {
    Write-Error "SSH private key not found at: $KeyPath`nPlease verify your Steam Deck SSH key setup first."
    exit 1
}

if ($UpdateOrDLC) {
    $RemoteDir = "/home/deck/Downloads/switch_updates"
}

$validExts = @(".xci", ".nsp", ".nca", ".nro", ".nso")
$files = New-Object System.Collections.Generic.List[System.IO.FileInfo]

foreach ($p in $Path) {
    $resolvedPaths = @()
    if (Test-Path -LiteralPath $p) {
        $resolvedPaths = @((Get-Item -LiteralPath $p).FullName)
    } else {
        $resolved = Resolve-Path -Path $p -ErrorAction SilentlyContinue
        if ($resolved) {
            $resolvedPaths = @($resolved | ForEach-Object { $_.Path })
        }
    }
    if ($resolvedPaths.Count -eq 0) {
        Write-Warning "Path not matched: $p"
        continue
    }
    foreach ($rp in $resolvedPaths) {
        $item = Get-Item -LiteralPath $rp
        if ($item.PSIsContainer) {
            Get-ChildItem -LiteralPath $item.FullName -File | ForEach-Object {
                if ($validExts -contains $_.Extension.ToLowerInvariant()) {
                    $files.Add($_)
                }
            }
        } else {
            if ($validExts -contains $item.Extension.ToLowerInvariant()) {
                $files.Add($item)
            } else {
                Write-Warning "Skipping non-Switch ROM file: $($item.Name)"
            }
        }
    }
}

if ($files.Count -eq 0) {
    Write-Error "No valid Switch ROM files (.xci / .nsp / .nca / .nro / .nso) found."
    exit 1
}

$target = "$DeckUser@$DeckHost"
Write-Host "==> Checking Steam Deck SSH connectivity ($target)..." -ForegroundColor Cyan
$sshCheck = & ssh -o BatchMode=yes -o ConnectTimeout=5 -i $KeyPath $target "mkdir -p '$RemoteDir' && df -BG --output=avail '$RemoteDir' | tail -n 1"
if ($LASTEXITCODE -ne 0) {
    Write-Error "Cannot connect to Steam Deck ($target). Make sure Steam Deck is awake and on the same Wi-Fi (or pass -DeckHost <IP>)."
    exit 1
}

$availGB = ($sshCheck | Out-String).Trim()
$totalBytes = ($files | Measure-Object -Property Length -Sum).Sum
$totalGB = [math]::Round($totalBytes / 1GB, 2)
Write-Host "Steam Deck free space: $availGB | Uploading $($files.Count) file(s) ($totalGB GB) -> $RemoteDir" -ForegroundColor Green

$uploaded = 0
$skipped = 0

foreach ($f in $files) {
    $sizeGB = [math]::Round($f.Length / 1GB, 2)
    $name = $f.Name

    if (-not $UpdateOrDLC -and ($name -match '(?i)(^|[\s_\[\(])(upd|update|dlc|patch)([\s_\]\)]|$)') -and ($name -notmatch '(?i)1G\+')) {
        Write-Warning "Notice: '$name' looks like a standalone Update/DLC. Consider re-running with -UpdateOrDLC so SRM won't scan it as a duplicate game."
    }

    # Check if already present with identical byte size on Deck (single-quoted for PowerShell 5.1 + bash safety)
    if (-not $Force) {
        $escapedRemotePath = ("$RemoteDir/$name") -replace "'", "'\''"
        $remoteSizeRaw = & ssh -o BatchMode=yes -i $KeyPath $target "stat -c %s '$escapedRemotePath' 2>/dev/null || echo -1"
        $remoteSize = ($remoteSizeRaw | Out-String).Trim()
        if ($remoteSize -eq "$($f.Length)") {
            Write-Host "[SKIP] Already exists on Deck with identical size ($sizeGB GB): $name" -ForegroundColor Yellow
            $skipped++
            continue
        }
    }

    Write-Host "[UPLOAD] $name ($sizeGB GB)..." -ForegroundColor Cyan
    & scp -o BatchMode=yes -i $KeyPath -- $f.FullName "${target}:$RemoteDir/"
    if ($LASTEXITCODE -ne 0) {
        Write-Error "SCP failed for $name"
        exit 1
    }
    $uploaded++
}

Write-Host ""
Write-Host "Done! Uploaded: $uploaded | Skipped: $skipped" -ForegroundColor Green
if ($UpdateOrDLC) {
    Write-Host "Next steps on Steam Deck (Desktop Mode):" -ForegroundColor Yellow
    Write-Host "  1. Open Eden -> File -> Install Files to NAND -> pick files from ~/Downloads/switch_updates"
    Write-Host "  2. After installation succeeds, you can delete ~/Downloads/switch_updates to save disk space."
} else {
    Write-Host "Next steps to add new game(s) to Steam Gaming Mode:" -ForegroundColor Yellow
    Write-Host "  1. Switch Steam Deck to Desktop Mode and launch Steam ROM Manager (click Yes to close Steam)."
    Write-Host "  2. Click 'Parse' (Nintendo Switch - Eden parser is already configured with SaveHub pre-launch sync!)."
    Write-Host "  3. Confirm artwork -> click 'Save to Steam' -> Return to Gaming Mode."
    Write-Host "  (Tip: Make sure the game region/TitleID and Update/DLC version match your phone Eden so saves stay 100% compatible.)"
}
