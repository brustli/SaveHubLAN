# SaveHub LAN Cross-Platform Build Script (Windows Server + Linux Steam Deck Agent)
# Usage: powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $RepoRoot

$GoBin = (Get-Command go -ErrorAction SilentlyContinue).Source
if (-not $GoBin) {
    $DefaultGo = "C:\Program Files\Go\bin\go.exe"
    if (Test-Path $DefaultGo) {
        $GoBin = $DefaultGo
    } else {
        throw "Go compiler not found. Please install Go 1.22+ from https://go.dev/dl/"
    }
}

$DistDir = Join-Path $RepoRoot "dist"
$AgentBinDir = Join-Path $RepoRoot "data\agent-bin"
New-Item -ItemType Directory -Force -Path $DistDir, $AgentBinDir | Out-Null

Write-Host "==> Running unit & integration tests..." -ForegroundColor Cyan
$env:CGO_ENABLED = "0"
& $GoBin test ./...
if ($LASTEXITCODE -ne 0) { throw "go test failed!" }

# Note: Windows binary intentionally omits -s -w to avoid false-positive Windows Defender heuristics on unsigned Go binaries.
Write-Host "==> Building Windows PC Server (windows/amd64, CGO_ENABLED=0)..." -ForegroundColor Cyan
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$env:CGO_ENABLED = "0"
& $GoBin build -ldflags "-H=windowsgui" -o (Join-Path $DistDir "savehub-server.exe") ./cmd/savehub-server
if ($LASTEXITCODE -ne 0) { throw "Windows build failed!" }

Write-Host "==> Building Steam Deck Agent (linux/amd64, CGO_ENABLED=0)..." -ForegroundColor Cyan
$env:GOOS = "linux"
$env:GOARCH = "amd64"
$env:CGO_ENABLED = "0"
& $GoBin build -ldflags "-s -w" -o (Join-Path $DistDir "savehub-agent") ./cmd/savehub-agent
if ($LASTEXITCODE -ne 0) { throw "Linux agent build failed!" }

Copy-Item (Join-Path $DistDir "savehub-agent") (Join-Path $AgentBinDir "savehub-agent") -Force

Write-Host ""
Write-Host "Build completed successfully!" -ForegroundColor Green
Get-Item (Join-Path $DistDir "savehub-server.exe"), (Join-Path $DistDir "savehub-agent") |
    Select-Object Name, @{Name="SizeMB";Expression={[math]::Round($_.Length/1MB,2)}}, LastWriteTime |
    Format-Table -AutoSize
Write-Host "Steam Deck agent has also been staged to data\agent-bin\savehub-agent for LAN one-line install." -ForegroundColor Gray
