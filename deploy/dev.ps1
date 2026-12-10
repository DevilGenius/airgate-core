param(
  [ValidateSet('start', 'stop', 'restart', 'status', 'build', 'restore')]
  [string]$Action = 'start',

  [switch]$Db,
  [switch]$Build,
  [switch]$Install,
  [switch]$ForcePortStop,
  [string]$ConfigFile = (Join-Path $PSScriptRoot '..\backend\config.yaml')
)

$ErrorActionPreference = 'Stop'
if ($PSVersionTable.PSVersion.Major -lt 7) { throw 'PowerShell 7+ is required.' }
if ($Db -and $Action -notin @('start', 'stop')) { throw '-Db is only supported with start and stop.' }

$core = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$workspace = Split-Path -Parent $core
$postgresData = Join-Path $workspace 'data\postgres'
$serviceName = 'airgate-postgres'

function Assert-LocalPostgres {
  $image = (Get-ItemProperty -LiteralPath "HKLM:\SYSTEM\CurrentControlSet\Services\$serviceName").ImagePath
  $serviceCommand = [regex]::Match($image, '^"(?<tool>[^"]+\\pg_ctl\.exe)"\s+runservice\b.*?\s-D\s+"(?<data>[^"]+)"', 'IgnoreCase')
  if (-not $serviceCommand.Success -or $serviceCommand.Groups['data'].Value -ne $postgresData) {
    throw "$serviceName does not point to the AirGate workspace data directory: $postgresData"
  }
  $serviceCommand.Groups['tool'].Value
}

function Set-LocalPostgres([System.ServiceProcess.ServiceControllerStatus]$Status) {
  $service = Get-Service -Name $serviceName
  if ($service.Status -eq $Status) { return }
  if ($Status -eq 'Running') {
    Start-Service -Name $serviceName
  } else {
    Stop-Service -Name $serviceName
  }
  $service.WaitForStatus($Status, [TimeSpan]::FromSeconds(60))
}

function Invoke-Dev([string]$DevAction) {
  & (Join-Path $PSScriptRoot 'dev.lan.ps1') -Action $DevAction -UseLocalDatabase -EntryPoint 'dev.ps1' `
    -ConfigFile $ConfigFile -Build:$Build -Install:$Install -ForcePortStop:$ForcePortStop
}

function Start-LocalDev {
  $alreadyRunning = (Get-Service -Name $serviceName).Status -eq 'Running'
  Set-LocalPostgres Running
  try {
    Invoke-Dev start
  } catch {
    if (-not $alreadyRunning) { Set-LocalPostgres Stopped }
    throw
  }
}

function Stop-LocalDev {
  try {
    Invoke-Dev stop
  } finally {
    Set-LocalPostgres Stopped
  }
}

if ($Action -eq 'build') {
  Invoke-Dev build
  return
}

$pgCtl = Assert-LocalPostgres
if ($Action -eq 'status') {
  Get-Service -Name $serviceName | Format-Table Name, Status -AutoSize
  Invoke-Dev status
  return
}

$stateDir = New-Item -ItemType Directory -Path (Join-Path $core '.dev') -Force
$lockPath = Join-Path $stateDir.FullName 'local-postgres.lock'
try {
  $operation = [IO.File]::Open($lockPath, 'OpenOrCreate', 'ReadWrite', 'None')
} catch [IO.IOException] {
  throw "Another local deployment command holds the lock: $lockPath"
}
try {
  if ($Db) {
    $databaseStatus = if ($Action -eq 'start') { 'Running' } else { 'Stopped' }
    Set-LocalPostgres $databaseStatus
    Get-Service -Name $serviceName | Format-Table Name, Status -AutoSize
    return
  }
  switch ($Action) {
    'start' { Start-LocalDev }
    'stop' { Stop-LocalDev }
    'restart' { Stop-LocalDev; Start-LocalDev }
    'restore' {
      . (Join-Path $PSScriptRoot 'restore.local.ps1')
      Restore-LocalPostgres $workspace $postgresData $pgCtl $ConfigFile
    }
  }
} finally {
  $operation.Dispose()
}
