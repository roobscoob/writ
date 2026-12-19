# Installs (or updates) writ-outpost as a Windows service, from
# ~\writ-install\{writ-outpost.exe,outpost.json}; an update can leave out
# outpost.json. Run as an administrator.
#
# Commands run as the local account "agent", a standard user whose random
# password only the outpost (running as SYSTEM) can read.
$ErrorActionPreference = 'Stop'
$src = Join-Path $HOME 'writ-install'
$bin = 'C:\Program Files\writ'
$data = 'C:\ProgramData\writ'

New-Item -ItemType Directory -Force $bin, $data | Out-Null
# Only SYSTEM and Administrators may read the config (with its token), the
# host key, the password and the log.
icacls $data /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' | Out-Null

if (-not (Get-LocalUser -Name agent -ErrorAction SilentlyContinue)) {
    $bytes = New-Object byte[] 24
    [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($bytes)
    $password = [Convert]::ToBase64String($bytes)
    New-LocalUser -Name agent -Password (ConvertTo-SecureString $password -AsPlainText -Force) `
        -PasswordNeverExpires -UserMayNotChangePassword -AccountNeverExpires `
        -Description 'writ runs agent commands as this user' | Out-Null
    Add-LocalGroupMember -Group (Get-LocalGroup -SID 'S-1-5-32-545') -Member agent # Users
    Set-Content -Path "$data\agent-password" -Value $password -NoNewline
    # Keep it off the sign-in screen.
    $userList = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList'
    New-Item -Force $userList | Out-Null
    New-ItemProperty -Force -Path $userList -Name agent -Value 0 -PropertyType DWord | Out-Null
}

# Each command's script, readable but not writable by agent: what runs is
# what was recorded.
$run = 'C:\ProgramData\writ-run'
New-Item -ItemType Directory -Force $run | Out-Null
icacls $run /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' 'agent:(OI)(CI)RX' | Out-Null

$service = Get-Service writ-outpost -ErrorAction SilentlyContinue
if ($service) { Stop-Service writ-outpost }
Copy-Item "$src\writ-outpost.exe" "$bin\writ-outpost.exe" -Force
# An update may bring just the binary and keep the config in place.
if (Test-Path "$src\outpost.json") { Copy-Item "$src\outpost.json" "$data\outpost.json" -Force }
if (-not $service) {
    $cmd = '"{0}\writ-outpost.exe" -config "{1}\outpost.json" -log "{1}\outpost.log"' -f $bin, $data
    New-Service -Name writ-outpost -DisplayName 'writ outpost' -StartupType Automatic -BinaryPathName $cmd | Out-Null
    sc.exe failure writ-outpost reset= 86400 actions= restart/5000/restart/5000/restart/30000 | Out-Null
}
Start-Service writ-outpost
Remove-Item -Recurse -Force $src
Get-Service writ-outpost | Format-Table -AutoSize Status, Name
