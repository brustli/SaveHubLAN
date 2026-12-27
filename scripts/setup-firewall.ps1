# SaveHub LAN Windows Firewall Setup Script
# Allows inbound LAN access on TCP port 8765 (Private network profile by default)
# Run as Administrator: powershell -ExecutionPolicy Bypass -File .\scripts\setup-firewall.ps1

param(
    [int]$Port = 8765,
    [switch]$IncludePublic
)

$ErrorActionPreference = "Stop"

$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole(
    [Security.Principal.WindowsBuiltInRole]::Administrator
)
if (-not $isAdmin) {
    Write-Host "Requesting Administrator privileges to configure Windows Firewall..." -ForegroundColor Yellow
    $argList = "-NoProfile -ExecutionPolicy Bypass -File `"$PSCommandPath`" -Port $Port"
    if ($IncludePublic) { $argList += " -IncludePublic" }
    Start-Process powershell -Verb RunAs -ArgumentList $argList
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
Write-Host "Android & Steam Deck on the same Wi-Fi can now reach port $Port." -ForegroundColor Cyan
Read-Host "Press Enter to close"
