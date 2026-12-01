# Installs (or repairs, or updates) the Ask Chief bridge on Windows.
#
# Run in an elevated PowerShell:
#
#   powershell -ExecutionPolicy Bypass -File .\install.ps1
#
# It downloads the bridge's release for this machine, checks its SHA-256,
# installs it as the Windows service "askchief-bridge" running as its own
# account NT SERVICE\askchief-bridge, runs the configuration (it asks for the
# bridge's one-time setup code from Ask Chief's Connectors page, then you
# choose the database and what Ask Chief may read), then starts the service
# and waits until it is connected. Running it again keeps your configuration
# and repairs or updates the rest.
#
# Options:
#   -Code CODE        the setup code (else asked for, the first time)
#   -Relay URL        the relay's address (default https://relay.askchief.ai)
#   -Catalog FILE     a signed detection catalog file (offline installs)
#   -Selection FILE   apply a selection file instead of opening the screen
#   -SkipConfigure    don't open the screen (keep the current configuration)
#   -ExePath FILE     install this askchief-bridge.exe instead of downloading
#   -ExpectedSha256 H that file's SHA-256 (else the release's is expected)
#
# Source: https://github.com/lateralus-ai/askchief-local

[CmdletBinding()]
param(
    [string]$Code = "",
    [string]$Relay = "",
    [string]$Catalog = "",
    [string]$Selection = "",
    [switch]$SkipConfigure,
    [string]$ExePath = "",
    [string]$ExpectedSha256 = ""
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

# The release this script installs, and each binary's SHA-256. A new release
# changes these lines.
$Version = "v0.2.0"
$Sha256 = @{
    "amd64" = ""
    "arm64" = ""
}

$Service = "askchief-bridge"
$Account = "NT SERVICE\askchief-bridge"
$InstallDir = Join-Path $env:ProgramFiles "AskChief\Bridge"
$DataDir = Join-Path $env:ProgramData "AskChief\Bridge"
$Exe = Join-Path $InstallDir "askchief-bridge.exe"
$Config = Join-Path $DataDir "config.json"

function Say($msg) { Write-Host "==> $msg" }
function Die($msg) { Write-Host "error: $msg" -ForegroundColor Red; exit 1 }

$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Die "run this in an elevated PowerShell (Run as administrator)."
}

$arch = switch ($env:PROCESSOR_ARCHITECTURE) {
    "AMD64" { "amd64" }
    "ARM64" { "arm64" }
    default { Die "unsupported processor architecture $($env:PROCESSOR_ARCHITECTURE)" }
}

# 1. The folders.
New-Item -ItemType Directory -Force -Path $InstallDir, $DataDir | Out-Null
if (Test-Path $Config) { Say "Keeping the existing configuration in $Config" }

# 2. The program: the release for this machine, checked.
function Get-Sha256($path) {
    $sha = [Security.Cryptography.SHA256]::Create()
    $f = [IO.File]::OpenRead($path)
    try { ([BitConverter]::ToString($sha.ComputeHash($f)) -replace "-", "").ToLowerInvariant() } finally { $f.Dispose(); $sha.Dispose() }
}

$tmp = Join-Path ([IO.Path]::GetTempPath()) ("askchief-bridge-" + [Guid]::NewGuid().ToString("N") + ".exe")
try {
    if ($ExePath) {
        Copy-Item $ExePath $tmp
    } else {
        $base = "https://github.com/lateralus-ai/askchief-local/releases/download/$Version"
        Say "Downloading the bridge $Version ($arch)"
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
        Invoke-WebRequest -UseBasicParsing -Uri "$base/askchief-bridge-windows-$arch.exe" -OutFile $tmp
    }
    $got = Get-Sha256 $tmp
    $want = if ($ExpectedSha256) { $ExpectedSha256.ToLowerInvariant() } else { $Sha256[$arch] }
    if (-not $want) {
        # Not pinned in this script: the release's own SHA256SUMS.
        $sums = (Invoke-WebRequest -UseBasicParsing -Uri "https://github.com/lateralus-ai/askchief-local/releases/download/$Version/SHA256SUMS").Content
        if ($sums -is [byte[]]) { $sums = [Text.Encoding]::ASCII.GetString($sums) }
        $line = ($sums -split "`n") | Where-Object { $_ -match "askchief-bridge-windows-$arch\.exe" } | Select-Object -First 1
        if (-not $line) { Die "SHA256SUMS of $Version has no line for windows-$arch" }
        $want = ($line -split "\s+")[0].ToLowerInvariant()
    }
    if ($got -ne $want) { Die "the downloaded bridge's SHA-256 is $got, expected ${want}: not installed." }
    Say "SHA-256 checked: $got"
    if (Get-Command gh -ErrorAction SilentlyContinue) {
        Say "To check its build provenance too: gh attestation verify `"$Exe`" --repo lateralus-ai/askchief-local"
    }

    # Replace the program only when it changed (stopping the service first).
    if (-not (Test-Path $Exe) -or (Get-Sha256 $Exe) -ne $got) {
        if (Get-Service -Name $Service -ErrorAction SilentlyContinue) {
            & $Exe service stop | Out-Null
        }
        Copy-Item -Force $tmp $Exe
        Say "Installed $Exe"
    }
} finally {
    Remove-Item -Force -ErrorAction SilentlyContinue $tmp
}

# 3. The service (its account exists from here on), then the data folder's
#    access: SYSTEM, Administrators, and the service's account alone.
& $Exe service install -config $Config
if ($LASTEXITCODE -ne 0) { Die "installing the service failed" }
& icacls $DataDir /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" "${Account}:(OI)(CI)M" | Out-Null
if ($LASTEXITCODE -ne 0) { Die "setting the data folder's access failed" }
& icacls "$DataDir\*" /reset /T /C /Q | Out-Null

# 4. The configuration: the setup code, then what Ask Chief may read.
$extra = @()
if ($Code) { $extra += @("-code", $Code) }
if ($Relay) { $extra += @("-relay", $Relay) }
if ($Catalog) { $extra += @("-catalog", $Catalog) }
if ($Selection) {
    & $Exe configure -config $Config -selection $Selection @extra
    if ($LASTEXITCODE -ne 0) { Die "applying the selection failed" }
} elseif (-not $SkipConfigure) {
    Say "Configuring. For Windows authentication, the login is $Account."
    & $Exe configure -config $Config @extra
    if ($LASTEXITCODE -ne 0) { Die "the configuration failed" }
} elseif (-not (Test-Path $Config)) {
    Die "no configuration yet: run without -SkipConfigure (with the setup code)"
}

# 5. Start, and wait until connected.
& $Exe service start
if ($LASTEXITCODE -ne 0) { Die "starting the service failed" }
Say "Waiting for the bridge to connect to Ask Chief"
for ($i = 0; $i -lt 30; $i++) {
    Start-Sleep -Seconds 2
    $out = & $Exe status -config $Config 2>&1
    if ($LASTEXITCODE -eq 0) {
        Say "$out"
        Say "Done. The bridge runs as the service '$Service'; its log is $DataDir\bridge.log and the Windows Event Log."
        exit 0
    }
}
Write-Host "$out"
Die "the bridge did not report connected within a minute: see $DataDir\bridge.log"
