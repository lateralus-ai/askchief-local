# Removes the Ask Chief bridge from this Windows server: stops and removes
# its service and program. Its configuration (with the database credential)
# is kept unless -RemoveData is given.
#
#   powershell -ExecutionPolicy Bypass -File .\uninstall.ps1 [-RemoveData]
#
# The SQL Server login the configuration screen granted access to is not
# dropped here; an administrator removes it with, for example:
#   DROP USER [askchief]; DROP LOGIN [askchief];
#   (or [NT SERVICE\askchief-bridge] with Windows authentication)
# Revoke the bridge on Ask Chief's Connectors page too.

[CmdletBinding()]
param([switch]$RemoveData)

$ErrorActionPreference = "Stop"

$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Host "error: run this in an elevated PowerShell (Run as administrator)." -ForegroundColor Red
    exit 1
}

$InstallDir = Join-Path $env:ProgramFiles "AskChief\Bridge"
$DataDir = Join-Path $env:ProgramData "AskChief\Bridge"
$Exe = Join-Path $InstallDir "askchief-bridge.exe"

if (Test-Path $Exe) {
    & $Exe service uninstall
    if ($LASTEXITCODE -ne 0) { Write-Host "error: removing the service failed" -ForegroundColor Red; exit 1 }
} elseif (Get-Service -Name "askchief-bridge" -ErrorAction SilentlyContinue) {
    Stop-Service -Name "askchief-bridge" -Force -ErrorAction SilentlyContinue
    & sc.exe delete askchief-bridge | Out-Null
}
Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $InstallDir
Write-Host "==> Removed the service and $InstallDir"
if ($RemoveData) {
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $DataDir
    Write-Host "==> Removed $DataDir (configuration and log)"
} else {
    Write-Host "==> Kept $DataDir (configuration and log); -RemoveData removes it"
}
