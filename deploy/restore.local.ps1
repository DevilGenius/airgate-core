function Get-LatestAirGateDump([string]$Workspace) {
  Get-ChildItem -LiteralPath $Workspace -File -Filter 'airgate-postgres-*.dump' |
    Where-Object { $_.Extension -eq '.dump' -and -not ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) } |
    Sort-Object -Descending -Property @{ Expression = {
      $name = $_.BaseName.Substring('airgate-postgres-'.Length)
      $culture = [Globalization.CultureInfo]::InvariantCulture
      $parsed = [DateTimeOffset]::MinValue
      if ([DateTimeOffset]::TryParseExact($name, "yyyyMMdd'T'HHmmss'Z'", $culture, 'AssumeUniversal', [ref]$parsed) -or
          [DateTimeOffset]::TryParseExact($name, 'yyyyMMdd-HHmmss', $culture, 'AssumeLocal', [ref]$parsed)) {
        $parsed.UtcDateTime
      } else {
        $_.LastWriteTimeUtc
      }
    } }, LastWriteTimeUtc | Select-Object -First 1
}

function Get-AirGateRestorePassword([string]$SourceConfig) {
  $database = @{}
  $section = ''
  foreach ($line in Get-Content -LiteralPath $SourceConfig) {
    if ($line -match '^[^\s#]') { $section = if ($line -match '^database:\s*(?:#.*)?$') { 'database' } else { '' } }
    if ($section -eq 'database' -and $line -match '^  (?<key>user|password|dbname)\s*:\s*(?<value>.*?)\s*$') {
      $key = $Matches.key
      $value = $Matches.value
      $database[$key] = if ($value -match "^'((?:[^']|'')*)'\s*(?:#.*)?$") {
        $Matches[1].Replace("''", "'")
      } elseif ($value -match '^("(?:[^"\\]|\\.)*")\s*(?:#.*)?$') {
        ConvertFrom-Json -InputObject $Matches[1]
      } else {
        $value -replace '\s+#.*$', ''
      }
    }
  }
  if ($database.user -ne 'appuser' -or $database.dbname -ne 'airgate' -or -not $database.password) {
    throw 'The local backup expects database airgate and the appuser password from the development configuration.'
  }
  $database.password
}

function Invoke-LocalRestoreQuery([string]$Psql, [int]$Port, [string]$UserName, [string]$DatabaseName, [string]$Sql) {
  $result = & $Psql -X -w -At -v ON_ERROR_STOP=1 -h 127.0.0.1 -p $Port -U $UserName -d $DatabaseName -c $Sql
  if ($LASTEXITCODE -ne 0) { throw "PostgreSQL query failed for $DatabaseName on local port $Port." }
  $result
}

function Assert-RestoreDirectory([string]$Path, [string]$DataRoot) {
  $item = Get-Item -LiteralPath $Path -Force
  if (-not $item.PSIsContainer -or $item.FullName -ne $Path -or $item.Parent.FullName -ne $DataRoot -or
      ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
    throw "Unexpected PostgreSQL directory: $Path"
  }
  if (Get-ChildItem -LiteralPath $Path -Force -Recurse -Attributes ReparsePoint | Select-Object -First 1) {
    throw "PostgreSQL directory contains a junction or symbolic link: $Path"
  }
}

function Restore-LocalPostgres([string]$Workspace, [string]$PostgresData, [string]$PgCtl, [string]$SourceConfig) {
  $archive = Get-LatestAirGateDump $Workspace
  if (-not $archive) { throw "No airgate-postgres-*.dump backup found in $Workspace." }
  $bin = Split-Path -Parent $PgCtl
  $psql = Join-Path $bin 'psql.exe'
  $restore = Join-Path $bin 'pg_restore.exe'
  $toc = & $restore --list $archive.FullName
  if ($LASTEXITCODE -ne 0 -or -not ($toc -match '^;\s+dbname:\s+airgate\s*$')) {
    throw "Invalid AirGate backup: $($archive.Name)"
  }
  $appPassword = Get-AirGateRestorePassword $SourceConfig
  $dataRoot = Split-Path -Parent $PostgresData
  $rootItem = Get-Item -LiteralPath $dataRoot -Force
  if ($rootItem.FullName -ne $dataRoot -or ($rootItem.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
    throw "Unexpected AirGate data path: $dataRoot"
  }
  Assert-RestoreDirectory $PostgresData $dataRoot
  $tag = (Get-Date -Format 'yyyyMMdd-HHmmss') + '-' + [Guid]::NewGuid().ToString('N').Substring(0, 8)
  $staging = Join-Path $dataRoot "postgres-restore-$tag"
  $rollback = "$staging-rollback"
  if ((Test-Path -LiteralPath $staging) -or (Test-Path -LiteralPath $rollback)) { throw 'Restore paths already exist.' }

  $wasRunning = (Get-Service -Name $serviceName).Status -eq 'Running'
  $savedEnvironment = @{}
  foreach ($name in @('PGPASSWORD','PGSERVICE','PGSERVICEFILE','PGPASSFILE','PGHOSTADDR','PGOPTIONS','PGSSLMODE','PGGSSENCMODE','PGTARGETSESSIONATTRS','AIRGATE_RESTORE_PASSWORD')) {
    $savedEnvironment[$name] = [Environment]::GetEnvironmentVariable($name)
    Remove-Item -LiteralPath "Env:$name" -ErrorAction SilentlyContinue
  }

  $temporaryRunning = $false
  try {
    $env:PGSSLMODE = 'disable'
    $env:PGGSSENCMODE = 'disable'
    $env:PGPASSWORD = $appPassword
    Set-LocalPostgres Running
    $otherObjects = Invoke-LocalRestoreQuery $psql 5432 appuser airgate @'
SELECT (SELECT count(*) FROM pg_database WHERE NOT datistemplate AND datname NOT IN ('postgres', 'airgate'))
     + (SELECT count(*) FROM pg_roles WHERE NOT starts_with(rolname, 'pg_') AND rolname NOT IN ('postgres', 'appuser'))
     + (SELECT count(*) FROM pg_tablespace WHERE spcname NOT IN ('pg_default', 'pg_global'))
'@
    if ($otherObjects -ne '0') { throw 'The local service has additional databases, roles, or tablespaces. Restore left them in place.' }
    if (-not $wasRunning) { Set-LocalPostgres Stopped }

    Write-Host "==> restoring $($archive.Name) into a temporary local PostgreSQL instance"
    $bootstrapPassword = [Convert]::ToBase64String([Security.Cryptography.RandomNumberGenerator]::GetBytes(32))
    $passwordFile = [IO.Path]::GetTempFileName()
    try {
      [IO.File]::WriteAllText($passwordFile, "$bootstrapPassword`n", [Text.UTF8Encoding]::new($false))
      & (Join-Path $bin 'initdb.exe') -D $staging -U postgres --auth=scram-sha-256 --encoding=UTF8 --locale=en-US --pwfile=$passwordFile
      if ($LASTEXITCODE -ne 0) { throw 'Temporary PostgreSQL initialization failed.' }
    } finally {
      Remove-Item -LiteralPath $passwordFile -Force
    }

    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    try { $listener.Start(); $port = $listener.LocalEndpoint.Port } finally { $listener.Stop() }
    $startupLog = Join-Path $staging 'restore-startup.log'
    & $PgCtl -D $staging -l $startupLog -o "-h 127.0.0.1 -p $port -c log_min_error_statement=panic" -w -t 60 start
    if ($LASTEXITCODE -ne 0) { throw 'Temporary PostgreSQL failed to start.' }
    $temporaryRunning = $true

    $env:PGPASSWORD = $bootstrapPassword
    $env:AIRGATE_RESTORE_PASSWORD = $appPassword
    @'
\getenv app_password AIRGATE_RESTORE_PASSWORD
CREATE ROLE appuser LOGIN PASSWORD :'app_password';
CREATE DATABASE airgate OWNER appuser TEMPLATE template0;
'@ | & $psql -X -w -q -v ON_ERROR_STOP=1 -h 127.0.0.1 -p $port -U postgres -d postgres -f -
    if ($LASTEXITCODE -ne 0) { throw 'Temporary database or role creation failed.' }
    Remove-Item -LiteralPath Env:AIRGATE_RESTORE_PASSWORD
    & $restore --exit-on-error --single-transaction --no-password -h 127.0.0.1 -p $port -U postgres -d airgate $archive.FullName
    if ($LASTEXITCODE -ne 0) { throw "Restore failed for $($archive.Name)." }
    Invoke-LocalRestoreQuery $psql $port postgres postgres 'ALTER ROLE postgres PASSWORD NULL' | Out-Null
    $env:PGPASSWORD = $appPassword
    $tablesQuery = "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'"
    $restoredTables = Invoke-LocalRestoreQuery $psql $port appuser airgate $tablesQuery
    if ([int]$restoredTables -lt 1) { throw 'The restored AirGate database has no public tables.' }
    & $PgCtl -D $staging -m fast -w -t 60 stop
    if ($LASTEXITCODE -ne 0) { throw 'Could not stop the restored PostgreSQL instance before switching data directories.' }
    $temporaryRunning = $false
    Remove-Item -LiteralPath $startupLog,(Join-Path $staging 'postmaster.opts') -Force

    Set-LocalPostgres Stopped
    foreach ($name in @('postgresql.conf','postgresql.auto.conf','pg_hba.conf','pg_hosts.conf','pg_ident.conf')) {
      $source = Join-Path $PostgresData $name
      if (Test-Path -LiteralPath $source -PathType Leaf) { Copy-Item -LiteralPath $source -Destination (Join-Path $staging $name) -Force }
    }
    $account = [Security.Principal.NTAccount]::new('NT SERVICE', $serviceName)
    $sid = $account.Translate([Security.Principal.SecurityIdentifier]).Value
    & icacls.exe $staging /grant ('*{0}:(OI)(CI)(M)' -f $sid) | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Could not grant the AirGate service access to the restored data.' }

    Assert-RestoreDirectory $PostgresData $dataRoot
    Assert-RestoreDirectory $staging $dataRoot
    # Rename in place only until the replacement passes its live check.
    [IO.Directory]::Move($PostgresData, $rollback)
    $installed = $false
    try {
      [IO.Directory]::Move($staging, $PostgresData)
      $installed = $true
      Set-LocalPostgres Running
      $actualTables = Invoke-LocalRestoreQuery $psql 5432 appuser airgate $tablesQuery
      if ($actualTables -ne $restoredTables) { throw 'The installed database did not match the verified restore.' }
    } catch {
      Set-LocalPostgres Stopped
      if ($installed) {
        Assert-RestoreDirectory $PostgresData $dataRoot
        [IO.Directory]::Move($PostgresData, $staging)
      }
      Assert-RestoreDirectory $rollback $dataRoot
      [IO.Directory]::Move($rollback, $PostgresData)
      throw
    }

    # Cleanup must not trigger rollback once deletion of the old data starts.
    Assert-RestoreDirectory $rollback $dataRoot
    Remove-Item -LiteralPath $rollback -Recurse -Force -ErrorAction Stop
    Write-Host "==> restored $($archive.Name) ($restoredTables public tables)"
  } finally {
    foreach ($name in $savedEnvironment.Keys) {
      if ($null -eq $savedEnvironment[$name]) {
        Remove-Item -LiteralPath "Env:$name" -ErrorAction SilentlyContinue
      } else {
        Set-Item -LiteralPath "Env:$name" -Value $savedEnvironment[$name]
      }
    }
    if (Test-Path -LiteralPath $PostgresData -PathType Container) {
      if ($wasRunning) { Set-LocalPostgres Running } else { Set-LocalPostgres Stopped }
    }
    if (Test-Path -LiteralPath $staging -PathType Container) {
      if ($temporaryRunning -or (Test-Path -LiteralPath (Join-Path $staging 'postmaster.pid'))) {
        & $PgCtl -D $staging -m fast -w -t 60 stop
        if ($LASTEXITCODE -ne 0) { throw "Stop the temporary instance before cleaning $staging." }
      }
      Assert-RestoreDirectory $staging $dataRoot
      Remove-Item -LiteralPath $staging -Recurse -Force
    }
  }
}
