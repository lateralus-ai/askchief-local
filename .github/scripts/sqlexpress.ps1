# CI only: install SQL Server Express (instance SQLEXPRESS) with TCP, the SQL
# Browser and mixed authentication, sa enabled with the password in
# $env:ASKCHIEF_IT_SA_PASSWORD. The runner's account is a sysadmin.
$ErrorActionPreference = "Stop"
choco install sql-server-express -y --no-progress
if ($LASTEXITCODE -ne 0) { throw "choco install failed" }
$id = (Get-ItemProperty "HKLM:\SOFTWARE\Microsoft\Microsoft SQL Server\Instance Names\SQL").SQLEXPRESS
$root = "HKLM:\SOFTWARE\Microsoft\Microsoft SQL Server\$id\MSSQLServer"
Set-ItemProperty "$root\SuperSocketNetLib\Tcp" -Name Enabled -Value 1
Set-ItemProperty "$root\SuperSocketNetLib\Tcp\IPAll" -Name TcpDynamicPorts -Value ""
Set-ItemProperty "$root\SuperSocketNetLib\Tcp\IPAll" -Name TcpPort -Value "1433"
Set-ItemProperty $root -Name LoginMode -Value 2
Restart-Service -Force 'MSSQL$SQLEXPRESS'
Set-Service SQLBrowser -StartupType Automatic
Start-Service SQLBrowser
$cn = New-Object System.Data.SqlClient.SqlConnection "Server=localhost\SQLEXPRESS;Integrated Security=true;Database=master"
$cn.Open()
$cmd = $cn.CreateCommand()
$pw = $env:ASKCHIEF_IT_SA_PASSWORD.Replace("'", "''")
$cmd.CommandText = "ALTER LOGIN sa WITH PASSWORD = N'$pw'; ALTER LOGIN sa ENABLE;"
[void]$cmd.ExecuteNonQuery()
$cn.Close()
Write-Host "SQL Server Express ready ($id), TCP 1433, mixed authentication"
