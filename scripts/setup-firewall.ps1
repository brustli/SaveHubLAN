# SaveHub LAN Windows Firewall Setup Script
# Allows inbound LAN access on TCP port 8765 (Private network profile by default)
# Pass -IncludeTailscale to also allow inbound access strictly from the Tailscale CGNAT mesh (100.64.0.0/10).
# Run as Administrator: powershell -ExecutionPolicy Bypass -File .\scripts\setup-firewall.ps1 [-IncludeTailscale]

param(
    [int]$Port = 8765,
    [switch]$IncludePublic,
    [switch]$IncludeTailscale,
    [switch]$NoPause
)

$ErrorActionPreference = "Stop"

$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole(
    [Security.Principal.WindowsBuiltInRole]::Administrator
)
if (-not $isAdmin) {
    Write-Host "Requesting Administrator privileges to configure Windows Firewall..." -ForegroundColor Yellow
    $argList = "-NoProfile -ExecutionPolicy Bypass -File `"$PSCommandPath`" -Port $Port"
    if ($IncludePublic) { $argList += " -IncludePublic" }
    if ($IncludeTailscale) { $argList += " -IncludeTailscale" }
    if ($NoPause) { $argList += " -NoPause" }
    Start-Process powershell -Verb RunAs -ArgumentList $argList -Wait
    exit 0
}

$RuleName = "SaveHub LAN Server (TCP $Port)"
$Existing = Get-NetFirewallRule -DisplayName $RuleName -ErrorAction SilentlyContinue
if ($Existing) {
    Remove-NetFirewallRule -DisplayName $RuleName
}

$Profiles = @("Private")
if ($IncludePublic) {
    $Profiles += "Public"
}

New-NetFirewallRule `
    -DisplayName $RuleName `
    -Direction Inbound `
    -Protocol TCP `
    -LocalPort $Port `
    -Action Allow `
    -Profile $Profiles `
    -Description "Allow Android phone and Steam Deck on the local network to access SaveHub LAN." | Out-Null

Write-Host "Firewall rule created: $RuleName (Profile: $($Profiles -join ', '))" -ForegroundColor Green

if ($IncludeTailscale) {
    $TsRuleName = "SaveHub LAN Server - Tailscale (TCP $Port)"
    $ExistingTs = Get-NetFirewallRule -DisplayName $TsRuleName -ErrorAction SilentlyContinue
    if ($ExistingTs) {
        Remove-NetFirewallRule -DisplayName $TsRuleName
    }
    New-NetFirewallRule `
        -DisplayName $TsRuleName `
        -Direction Inbound `
        -Protocol TCP `
        -LocalPort $Port `
        -RemoteAddress "100.64.0.0/10" `
        -Action Allow `
        -Profile Any `
        -Description "Allow encrypted Tailscale peer devices (100.64.0.0/10) to access SaveHub LAN remotely." | Out-Null
    Write-Host "Firewall rule created: $TsRuleName (RemoteAddress: 100.64.0.0/10, Profile: Any)" -ForegroundColor Green
}

Write-Host "Android & Steam Deck can now reach port $Port." -ForegroundColor Cyan
if (-not $NoPause) {
    Read-Host "Press Enter to close"
}
