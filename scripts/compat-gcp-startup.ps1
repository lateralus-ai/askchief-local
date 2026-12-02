# Startup script for scripts/compat-gcp.sh's VMs (runs at every boot).
# First boot: installs the SQL Server Express named by the "sql-url"
# metadata (default instance, SQL logins, sa's password from "sa-password",
# TCP 1433 open). With "tls" = "old", turns TLS 1.1 and 1.2 off for servers
# (as on an unpatched Windows Server 2012) and reboots once. Each boot ends
# by writing "ASKCHIEF-READY <tls> <version>" to the serial port.
$ErrorActionPreference = 'Continue'
function Get-Md($k) { try { Invoke-RestMethod -Headers @{'Metadata-Flavor'='Google'} -Uri "http://metadata.google.internal/computeMetadata/v1/instance/attributes/$k" } catch { '' } }
function Say($m) { Write-Output "ASKCHIEF $m"; Write-Host "ASKCHIEF $m" }
$pw = Get-Md 'sa-password'; $url = Get-Md 'sql-url'; $tls = Get-Md 'tls'; if (-not $tls) { $tls = 'modern' }

if (-not (Get-Service MSSQLSERVER -ErrorAction SilentlyContinue)) {
  Say "installing from $url"
  Install-WindowsFeature Net-Framework-Core | Out-Null
  New-Item -ItemType Directory C:\sql -Force | Out-Null
  $exe = 'C:\sql\installer.exe'
  (New-Object Net.WebClient).DownloadFile($url, $exe)
  if ($url -like '*SSEI*') {
    & $exe /ACTION=Download MEDIAPATH=C:\sql\media /MEDIATYPE=Core /QUIET | Out-Null
    $exe = (Get-ChildItem C:\sql\media -Recurse -Filter 'SQLEXPR*.exe' | Select-Object -First 1).FullName
  }
  Start-Process $exe -ArgumentList '/q','/x:C:\sql\x' -Wait
  $args = @('/Q','/ACTION=Install','/FEATURES=SQLENGINE','/INSTANCENAME=MSSQLSERVER','/SECURITYMODE=SQL',"/SAPWD=$pw",
            '/TCPENABLED=1','/SQLSYSADMINACCOUNTS=BUILTIN\Administrators','/IACCEPTSQLSERVERLICENSETERMS','/UPDATEENABLED=0')
  $p = Start-Process C:\sql\x\setup.exe -ArgumentList $args -Wait -PassThru
  Say "setup exit $($p.ExitCode)"
  if ($p.ExitCode -ne 0) { Get-ChildItem 'C:\Program Files\Microsoft SQL Server' -Recurse -Filter Summary.txt | Select-Object -First 1 | Get-Content | Select-Object -First 40 | ForEach-Object { Say $_ } }
  New-NetFirewallRule -DisplayName 'SQL Server 1433' -Direction Inbound -Protocol TCP -LocalPort 1433 -Action Allow | Out-Null
}

$sch = 'HKLM:\SYSTEM\CurrentControlSet\Control\SecurityProviders\SCHANNEL\Protocols'
if ($tls -eq 'old' -and -not (Test-Path "$sch\TLS 1.2\Server")) {
  foreach ($v in 'TLS 1.1','TLS 1.2') {
    New-Item "$sch\$v\Server" -Force | Out-Null
    New-ItemProperty "$sch\$v\Server" -Name Enabled -Value 0 -PropertyType DWord -Force | Out-Null
    New-ItemProperty "$sch\$v\Server" -Name DisabledByDefault -Value 1 -PropertyType DWord -Force | Out-Null
  }
  Say 'TLS 1.1 and 1.2 off; rebooting'
  Restart-Computer -Force
  exit
}

Start-Service MSSQLSERVER -ErrorAction SilentlyContinue
$sqlcmd = (Get-ChildItem 'C:\Program Files\Microsoft SQL Server' -Recurse -Filter SQLCMD.EXE -ErrorAction SilentlyContinue | Select-Object -First 1).FullName
$v = & $sqlcmd -S localhost -U sa -P $pw -h -1 -Q "SET NOCOUNT ON; SELECT CAST(SERVERPROPERTY('ProductVersion') AS nvarchar(30))" 2>&1 | Select-Object -First 1
Say "READY $tls $v"
