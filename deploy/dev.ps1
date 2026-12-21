# Shared development lifecycle. Direct invocation manages local PostgreSQL;
# the LAN and LXC entry points use the database in their source config as-is.
param(
  [ValidateSet('start', 'stop', 'restart', 'status', 'build', 'restore')]
  [string]$Action = 'start',

  [switch]$Db,
  [switch]$Build,
  [switch]$Install,
  [switch]$ForcePortStop,
  [string]$ConfigFile,
  [ValidateSet('local', 'lan', 'lxc')]
  [string]$DevMode = 'local'
)

# Use simple parameter binding: advanced scripts reserve -Db for -Debug.
$ErrorActionPreference = 'Stop'
if ($args.Count) { throw "Unexpected argument: $($args[0])" }
if ($PSVersionTable.PSVersion.Major -lt 7) { throw 'PowerShell 7+ is required.' }
$UseLocalDatabase = $DevMode -eq 'local'
$EntryPoint = if ($UseLocalDatabase) { 'dev.ps1' } else { "dev.$DevMode.ps1" }
if (-not $UseLocalDatabase -and ($Db -or $Action -eq 'restore')) {
  throw 'Database management is only available through dev.ps1 in local mode.'
}
if ($Db -and $Action -notin @('start', 'stop')) { throw '-Db is only supported with start and stop.' }

$CoreRoot = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$WorkspaceRoot = Split-Path -Parent $CoreRoot
$PostgresData = Join-Path $WorkspaceRoot 'data\postgres'
$ServiceName = 'airgate-postgres'
$WebDir = Join-Path $CoreRoot "web"
$BackendDir = Join-Path $CoreRoot "backend"
$WebDist = Join-Path $WebDir "dist"
$WebDistEmbed = Join-Path $BackendDir "internal\web\webdist"
$StateDir = Join-Path $CoreRoot ".dev"
if (-not $PSBoundParameters.ContainsKey('ConfigFile')) {
  $sourceName = if ($DevMode -eq 'lxc') { 'config.lxc.yaml' } else { 'config.yaml' }
  $ConfigFile = Join-Path $BackendDir $sourceName
}
$DevConfigName = if ($UseLocalDatabase) { 'config.local.yaml' } else { [IO.Path]::GetFileName($ConfigFile) }
$DevConfigFile = Join-Path $StateDir $DevConfigName
$BackendPidFile = Join-Path $StateDir "backend.pid"
$FrontendPidFile = Join-Path $StateDir "frontend.pid"
$BackendOut = Join-Path $BackendDir "tmp\backend.out.log"
$BackendErr = Join-Path $BackendDir "tmp\backend.err.log"
$BackendDevExe = Join-Path $BackendDir "tmp\airgate-core-dev.exe"
$FrontendOut = Join-Path $WebDir "tmp\frontend.out.log"
$FrontendErr = Join-Path $WebDir "tmp\frontend.err.log"
$FrontendDevPort = 80
$LocalUnusedLintRan = $false

function New-PluginSpec([string]$Name, [string]$Repository, [string]$Package) {
  $root = Join-Path $WorkspaceRoot $Repository
  [pscustomobject]@{
    Name = $Name
    Root = $root
    WebDir = Join-Path $root 'web'
    BackendDir = Join-Path $root 'backend'
    WebDist = Join-Path $root 'web\dist'
    EmbedDir = Join-Path $root "backend\internal\$Package\webdist"
    WatchPidFile = Join-Path $StateDir "$Name-web.pid"
    WatchOut = Join-Path $root 'tmp\web-watch.out.log'
    WatchErr = Join-Path $root 'tmp\web-watch.err.log'
  }
}

function Write-Step([string]$Message) {
  Write-Host "==> $Message"
}

function Get-AvailablePluginSpecs {
  $declared = @(
    New-PluginSpec 'gateway-openai'     'airgate-openai'     'gateway'
    New-PluginSpec 'gateway-claude'     'airgate-claude'     'gateway'
    New-PluginSpec 'gateway-kiro'       'airgate-kiro'       'gateway'
    New-PluginSpec 'airgate-playground' 'airgate-playground' 'playground'
    New-PluginSpec 'payment-epay'       'airgate-epay'       'payment'
    New-PluginSpec 'airgate-health'     'airgate-health'     'health'
    New-PluginSpec 'airgate-studio'     'airgate-studio'     'studio'
  )
  foreach ($plugin in $declared) {
    $missing = @()
    if (-not (Test-Path $plugin.WebDir)) {
      $missing += "web: $($plugin.WebDir)"
    }
    if (-not (Test-Path $plugin.BackendDir)) {
      $missing += "backend: $($plugin.BackendDir)"
    }

    if ($missing.Count -gt 0) {
      Write-Step "skipping $($plugin.Name); missing $($missing -join '; ')"
      continue
    }

    $plugin
  }
}

function Invoke-InDir([string]$Directory, [string]$Command) {
  Write-Step "$Directory > $Command"
  Push-Location $Directory
  try {
    pwsh -NoLogo -NoProfile -Command $Command
    if ($LASTEXITCODE -ne 0) {
      throw "Command failed with exit code ${LASTEXITCODE}: $Command"
    }
  } finally {
    Pop-Location
  }
}

function Initialize-BuildEnvironment {
  $sharedCaches = Join-Path $WorkspaceRoot 'script\use-shared-caches.ps1'
  if (Test-Path -LiteralPath $sharedCaches -PathType Leaf) { & $sharedCaches }

  $env:GOTOOLCHAIN = "local"
  $env:GOPRIVATE = "github.com/DevilGenius/airgate-sdk"
  $env:GONOPROXY = "github.com/DevilGenius/airgate-sdk"
  $env:GONOSUMDB = "github.com/DevilGenius/airgate-sdk"
}

function Invoke-CoreUnusedLint {
  if ($script:LocalUnusedLintRan) {
    return
  }

  Write-Step "checking Go unused/staticcheck"
  Assert-Command "go"
  Push-Location $CoreRoot
  try {
    & go run ./backend/cmd/local-lint -unused
    if ($LASTEXITCODE -ne 0) {
      throw "Command failed with exit code ${LASTEXITCODE}: go run ./backend/cmd/local-lint -unused"
    }
    $script:LocalUnusedLintRan = $true
  } finally {
    Pop-Location
  }
}

function Assert-Command([string]$Name) {
  if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
    throw "Missing command: $Name"
  }
}

function Assert-WebDepsInstalled([string]$Directory, [string]$Name) {
  if (-not (Test-Path (Join-Path $Directory 'node_modules\vite\package.json'))) {
    throw "$Name web dependencies are missing or incomplete. Run: .\deploy\$EntryPoint start -Install -Build"
  }
}

function Assert-Paths {
  if (-not (Test-Path $WebDir)) {
    throw "Core web not found: $WebDir"
  }
  if (-not (Test-Path $BackendDir)) {
    throw "Core backend not found: $BackendDir"
  }
  foreach ($plugin in $PluginSpecs) {
    if (-not (Test-Path $plugin.WebDir)) {
      throw "$($plugin.Name) web not found: $($plugin.WebDir)"
    }
    if (-not (Test-Path $plugin.BackendDir)) {
      throw "$($plugin.Name) backend not found: $($plugin.BackendDir)"
    }
  }
}

function Ensure-Dirs {
  New-Item -ItemType Directory -Force -Path `
    $StateDir, `
    (Join-Path $BackendDir "tmp"), `
    (Join-Path $WebDir "tmp"), `
    $WebDistEmbed | Out-Null

  foreach ($plugin in $PluginSpecs) {
    New-Item -ItemType Directory -Force -Path `
      (Join-Path $plugin.Root "tmp"), `
      $plugin.EmbedDir | Out-Null
  }
}

function Install-Deps {
  Assert-Command "bun"
  Assert-Command "go"
  Invoke-InDir $WebDir 'bun install --frozen-lockfile'
  Invoke-InDir $BackendDir 'go mod download'
  foreach ($plugin in $PluginSpecs) {
    Ensure-PluginGoWork $plugin
    Invoke-InDir $plugin.WebDir 'bun install --frozen-lockfile'
    Invoke-InDir $plugin.BackendDir 'go mod download'
  }
}

function Sync-Webdist([string]$Root, [string]$Dist, [string]$Embed, [string]$Index) {
  if (-not (Test-Path -LiteralPath (Join-Path $Dist $Index) -PathType Leaf)) {
    throw "Missing $Dist\$Index. Run: .\deploy\$EntryPoint build"
  }

  $prefix = (Resolve-Path -LiteralPath $Root).Path + [IO.Path]::DirectorySeparatorChar
  $destination = (Resolve-Path -LiteralPath $Embed).Path
  if (-not $destination.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Refusing to sync outside $Root`: $destination"
  }

  Get-ChildItem -LiteralPath $destination -Force |
    Where-Object { $_.Name -ne '.gitkeep' } |
    Remove-Item -Recurse -Force
  Copy-Item -Path (Join-Path $Dist '*') -Destination $destination -Recurse -Force
  Write-Step "synced $Dist -> $destination"
}

function Ensure-PluginGoWork($Plugin) {
  $goWork = Join-Path $Plugin.BackendDir "go.work"
  $desired = @"
go 1.27.3

use .

replace github.com/DevilGenius/airgate-sdk => ../../airgate-sdk
"@

  if (-not (Test-Path $goWork) -or ((Get-Content -Raw $goWork) -ne $desired)) {
    Set-Content -Path $goWork -Value $desired
    Write-Step "wrote $($Plugin.Name) backend/go.work for local SDK"
  }
}

function ConvertTo-YamlSingleQuoted([string]$Value) {
  "'" + $Value.Replace("'", "''") + "'"
}

function Get-DevPluginYamlLines {
  $lines = [System.Collections.Generic.List[string]]::new()
  $lines.Add("  dev:")
  foreach ($plugin in $PluginSpecs) {
    $path = (Resolve-Path $plugin.BackendDir).Path.Replace("\", "/")
    $lines.Add("    - name: $($plugin.Name)")
    $lines.Add("      path: $(ConvertTo-YamlSingleQuoted $path)")
  }
  $lines.ToArray()
}

function Get-LocalDatabaseConfig([string[]]$Lines) {
  $settings = @{ host = '127.0.0.1'; port = '5432'; sslmode = 'disable' }
  $updated = [System.Collections.Generic.HashSet[string]]::new()
  $inDatabase = $false
  foreach ($line in $Lines) {
    if ($line -match '^[^\s#]') {
      $inDatabase = $line -match '^database:\s*(?:#.*)?$'
    }
    if ($inDatabase -and $line -match '^  (host|port|sslmode)\s*:') {
      $key = $Matches[1]
      if (-not $updated.Add($key)) { throw "Duplicate database setting: $key" }
      "  ${key}: $($settings[$key])"
    } else {
      $line
    }
  }
  if ($updated.Count -ne $settings.Count) { throw 'Local development config requires database.host, database.port, and database.sslmode.' }
}

function Write-DevConfig {
  $sourceConfig = $ConfigFile
  if (-not (Test-Path $sourceConfig)) {
    throw "Backend config not found: $sourceConfig"
  }

  $devLines = [string[]](Get-DevPluginYamlLines)
  $sourceLines = Get-Content -LiteralPath $sourceConfig
  if ($UseLocalDatabase) {
    $sourceLines = Get-LocalDatabaseConfig $sourceLines
  }
  $out = [System.Collections.Generic.List[string]]::new()
  $sawPlugins = $false
  $inPlugins = $false
  $insertedDev = $false
  $skippingDev = $false

  foreach ($line in $sourceLines) {
    if ($inPlugins) {
      if ($line -match "^\S" -and $line -notmatch "^plugins:\s*$") {
        if (-not $insertedDev) {
          $out.AddRange($devLines)
          $insertedDev = $true
        }
        $inPlugins = $false
        $skippingDev = $false
        $out.Add($line)
        continue
      }

      if ($skippingDev) {
        if ($line -match "^\s{2}[A-Za-z0-9_-]+:\s*") {
          $skippingDev = $false
        } else {
          continue
        }
      }

      if ($line -match "^\s{2}dev:\s*(\[\])?\s*$") {
        $out.AddRange($devLines)
        $insertedDev = $true
        $skippingDev = $true
        continue
      }
    }

    if ($line -match "^plugins:\s*$") {
      $sawPlugins = $true
      $inPlugins = $true
      $insertedDev = $false
      $skippingDev = $false
      $out.Add($line)
      continue
    }

    $out.Add($line)
  }

  if ($inPlugins -and -not $insertedDev) {
    $out.AddRange($devLines)
  }

  if (-not $sawPlugins) {
    if ($out.Count -gt 0 -and $out[$out.Count - 1].Trim() -ne "") {
      $out.Add("")
    }
    $out.Add("plugins:")
    $out.AddRange($devLines)
  }

  Set-Content -Path $DevConfigFile -Value $out
  Write-Step "wrote dev config with $($PluginSpecs.Count) plugins: $DevConfigFile"
  $DevConfigFile
}

function Build-Plugin($Plugin) {
  Ensure-PluginGoWork $Plugin
  Assert-WebDepsInstalled $Plugin.WebDir $Plugin.Name

  Invoke-InDir $Plugin.WebDir "bun run build"
  Sync-Webdist $Plugin.Root $Plugin.WebDist $Plugin.EmbedDir 'index.js'

  New-Item -ItemType Directory -Force -Path (Join-Path $Plugin.Root "bin") | Out-Null
  Invoke-InDir $Plugin.BackendDir "go build -o ..\bin\$($Plugin.Name) ."
}

function Build-All {
  Assert-Command "bun"
  Invoke-CoreUnusedLint
  Assert-WebDepsInstalled $WebDir "core"

  Invoke-InDir $WebDir "bun run build"
  Sync-Webdist $CoreRoot $WebDist $WebDistEmbed 'index.html'
  foreach ($plugin in $PluginSpecs) {
    Build-Plugin $plugin
  }
}

function Build-BackendDevBinary {
  Invoke-CoreUnusedLint
  Write-Step "building backend dev binary"
  Push-Location $BackendDir
  try {
    & go build -o $BackendDevExe ./cmd/server
    if ($LASTEXITCODE -ne 0) {
      throw "Command failed with exit code ${LASTEXITCODE}: go build -o $BackendDevExe ./cmd/server"
    }
  } finally {
    Pop-Location
  }
}

function Get-ProcessSnapshot([int]$ProcessId) {
  $proc = Get-Process -Id $ProcessId -ErrorAction SilentlyContinue
  if (-not $proc) {
    return $null
  }

  $startTime = $null
  try {
    $startTime = $proc.StartTime.ToUniversalTime()
  } catch {
  }

  $path = ""
  try {
    $path = [string]$proc.Path
  } catch {
  }

  [pscustomobject]@{
    pid = $ProcessId
    processName = [string]$proc.ProcessName
    processPath = $path
    startTimeUtc = $startTime
    startTimeTicks = if ($startTime) { $startTime.Ticks } else { $null }
  }
}

function Write-PidFile([string]$PidFile, [int]$ProcessId, [string]$Role) {
  $snapshot = Get-ProcessSnapshot $ProcessId
  $state = [pscustomobject]@{
    pid = $ProcessId
    role = $Role
    processName = if ($snapshot) { $snapshot.processName } else { $null }
    processPath = if ($snapshot) { $snapshot.processPath } else { $null }
    startTimeUtc = if ($snapshot -and $snapshot.startTimeUtc) { $snapshot.startTimeUtc.ToString("O") } else { $null }
    startTimeTicks = if ($snapshot) { $snapshot.startTimeTicks } else { $null }
  }

  $state | ConvertTo-Json -Compress | Set-Content -Path $PidFile
}

function Read-PidFile([string]$PidFile) {
  if (-not (Test-Path $PidFile)) {
    return $null
  }

  $raw = (Get-Content -Raw $PidFile).Trim()
  if ($raw -match "^\d+$") {
    return [pscustomobject]@{
      pid = [int]$raw
      role = $null
      startTimeUtc = $null
      legacy = $true
    }
  }

  try {
    $state = $raw | ConvertFrom-Json
    if ($null -eq $state.pid -or -not ([string]$state.pid -match "^\d+$")) {
      return $null
    }

    [pscustomobject]@{
      pid = [int]$state.pid
      role = [string]$state.role
      processName = [string]$state.processName
      processPath = [string]$state.processPath
      startTimeUtc = [string]$state.startTimeUtc
      startTimeTicks = if ($null -ne $state.startTimeTicks -and [string]$state.startTimeTicks -match "^\d+$") { [int64]$state.startTimeTicks } else { $null }
      legacy = $false
    }
  } catch {
    $null
  }
}

function Test-PidStateMatchesProcess($State) {
  if ($null -eq $State -or -not (Get-Process -Id $State.pid -ErrorAction SilentlyContinue)) {
    return $false
  }

  if ($State.legacy) {
    return $false
  }

  if ([string]::IsNullOrWhiteSpace($State.startTimeUtc)) {
    if ($null -eq $State.startTimeTicks) {
      return $false
    }
  }

  $actual = Get-ProcessSnapshot $State.pid
  if (-not $actual) {
    return $false
  }

  if (-not [string]::IsNullOrWhiteSpace($State.processName) -and $actual.processName -ne $State.processName) {
    return $false
  }

  if (-not [string]::IsNullOrWhiteSpace($State.processPath) -and -not [string]::IsNullOrWhiteSpace($actual.processPath)) {
    if ($actual.processPath -ne $State.processPath) {
      return $false
    }
  }

  if ($null -ne $State.startTimeTicks -and $null -ne $actual.startTimeTicks) {
    return [math]::Abs($actual.startTimeTicks - $State.startTimeTicks) -le ([timespan]::FromSeconds(10).Ticks)
  }

  if (-not [string]::IsNullOrWhiteSpace($State.startTimeUtc) -and $actual.startTimeUtc) {
    try {
      $expected = ([datetime]$State.startTimeUtc).ToUniversalTime()
      return [math]::Abs(($actual.startTimeUtc - $expected).TotalSeconds) -le 10
    } catch {
      return $false
    }
  }

  $false
}

function Stop-ProcessId([int]$ProcessId, [switch]$Tree) {
  if ($ProcessId -eq $PID) {
    Write-Step "refusing to stop current shell pid $ProcessId"
    return
  }
  if (-not (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue)) {
    return
  }

  if ($Tree) {
    & taskkill.exe /PID $ProcessId /T /F 2>$null | Out-Null
  } else {
    Stop-Process -Id $ProcessId -Force -ErrorAction SilentlyContinue
  }

  try {
    Wait-Process -Id $ProcessId -Timeout 3 -ErrorAction SilentlyContinue
  } catch {
  }

  if (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue) {
    Write-Step "pid $ProcessId did not exit within timeout"
  }
}

function Stop-FromPidFile([string]$Name, [string]$PidFile, [switch]$Tree, [int[]]$FallbackPorts = @(), [string[]]$FallbackProcessNames = @()) {
  if (-not (Test-Path $PidFile)) {
    if ($FallbackPorts.Count -gt 0) {
      Write-Step "$Name pid file not found; stopping matching listener ports instead"
      Stop-PortListeners $FallbackPorts -ExpectedProcessNames $FallbackProcessNames
    } else {
      Write-Step "$Name pid file not found"
    }
    return
  }

  $state = Read-PidFile $PidFile
  if (-not $state) {
    Write-Step "$Name pid file is invalid; removing $PidFile"
    Remove-Item -Force $PidFile -ErrorAction SilentlyContinue
    return
  }

  if ($state.legacy -and $FallbackPorts.Count -gt 0) {
    Write-Step "$Name pid file is legacy; stopping matching listener ports instead"
    Stop-PortListeners $FallbackPorts -ExpectedProcessNames $FallbackProcessNames
    Remove-Item -Force $PidFile -ErrorAction SilentlyContinue
    return
  }

  if ($state.legacy) {
    Write-Step "$Name pid file is legacy and cannot be safely validated; removing pid file only"
    Remove-Item -Force $PidFile -ErrorAction SilentlyContinue
    return
  }

  if (-not [string]::IsNullOrWhiteSpace($state.role) -and $state.role -ne $Name) {
    if ($FallbackPorts.Count -gt 0) {
      Write-Step "$Name pid file role mismatch ($($state.role)); stopping matching listener ports instead"
      Stop-PortListeners $FallbackPorts -ExpectedProcessNames $FallbackProcessNames
    } else {
      Write-Step "$Name pid file role mismatch ($($state.role)); removing pid file only"
    }
    Remove-Item -Force $PidFile -ErrorAction SilentlyContinue
    return
  }

  if (Test-PidStateMatchesProcess $state) {
    Write-Step "stopping $Name pid $($state.pid)"
    Stop-ProcessId $state.pid -Tree:$Tree
  } else {
    if ($FallbackPorts.Count -gt 0) {
      Write-Step "$Name pid $($state.pid) is stale or reused; stopping matching listener ports instead"
      Stop-PortListeners $FallbackPorts -ExpectedProcessNames $FallbackProcessNames
    } else {
      Write-Step "$Name pid $($state.pid) is stale or reused; removing pid file only"
    }
  }
  Remove-Item -Force $PidFile -ErrorAction SilentlyContinue
}

function Stop-PortListeners([int[]]$Ports, [string[]]$ExpectedProcessNames = @()) {
  foreach ($port in $Ports) {
    $listeners = Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue
    foreach ($listener in $listeners) {
      $listenerPid = [int]$listener.OwningProcess
      if ($listenerPid -le 0 -or $listenerPid -eq $PID) {
        continue
      }

      $proc = Get-Process -Id $listenerPid -ErrorAction SilentlyContinue
      $processName = if ($proc) { $proc.ProcessName } else { "unknown" }
      # Bun may run a CLI through a node.exe hardlink. Never match real Node.js by name.
      if ($processName -eq 'node' -and $ExpectedProcessNames -contains 'bun' -and
          $proc.FileVersionInfo.ProductName -eq 'Bun') {
        $processName = 'bun'
      }
      if ($ExpectedProcessNames.Count -gt 0 -and $ExpectedProcessNames -notcontains $processName) {
        Write-Step "skipping listener on port $port pid $listenerPid process $processName"
        continue
      }

      Write-Step "force stopping listener on port $port pid $listenerPid"
      Stop-ProcessId $listenerPid -Tree
    }
  }
}

function Stop-DevProcesses {
  foreach ($plugin in $PluginSpecs) {
    Stop-FromPidFile "$($plugin.Name) web watch" $plugin.WatchPidFile -Tree
  }
  Stop-FromPidFile "frontend" $FrontendPidFile -Tree -FallbackPorts @($FrontendDevPort) -FallbackProcessNames @("bun")
  Stop-FromPidFile "backend" $BackendPidFile -Tree -FallbackPorts @(9517) -FallbackProcessNames @("airgate-core-dev", "server")

  if ($ForcePortStop) {
    Stop-PortListeners @($FrontendDevPort, 9517)
  }
}

function Test-PortFree([int]$Port) {
  -not (Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue)
}

function Ensure-PluginDists {
  foreach ($plugin in $PluginSpecs) {
    Ensure-PluginGoWork $plugin
    if (-not (Test-Path (Join-Path $plugin.WebDist "index.js")) -or -not (Test-Path (Join-Path $plugin.EmbedDir "index.js"))) {
      Write-Step "$($plugin.Name) webdist is missing; building plugin"
      Build-Plugin $plugin
    }
  }
}

function Wait-DevReady($Process, [string]$Name, [scriptblock]$Ready, [string]$ErrorLog) {
  $timer = [Diagnostics.Stopwatch]::StartNew()
  while (-not $Process.HasExited) {
    if (& $Ready) { return }
    if ($timer.Elapsed.TotalSeconds -ge 90) {
      throw "$Name was not ready after 90s. Check $ErrorLog"
    }
    Start-Sleep -Milliseconds 250
  }
  throw "$Name exited during startup (code $($Process.ExitCode)). Check $ErrorLog"
}

function Wait-DevListener($Process, [int]$Port, [string]$ErrorLog) {
  $network = [Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties()
  Wait-DevReady $Process "port $Port" {
    $network.GetActiveTcpListeners().Port -contains $Port
  } $ErrorLog
}

function Start-PluginWatchers {
  # Limit concurrent SDK resolution and Vite builds, not the long-running watches.
  $pending = [Collections.Generic.Queue[object]]::new()
  foreach ($plugin in $PluginSpecs) {
    Remove-Item -Force $plugin.WatchOut, $plugin.WatchErr -ErrorAction SilentlyContinue
    $embedOutput = $plugin.EmbedDir.Replace("'", "''")
    $watchCommand = "bun run dev --outDir '$embedOutput' --emptyOutDir"
    $watch = Start-Process `
      -FilePath "pwsh" `
      -ArgumentList @("-NoLogo", "-NoProfile", "-Command", $watchCommand) `
      -WorkingDirectory $plugin.WebDir `
      -WindowStyle Hidden `
      -RedirectStandardOutput $plugin.WatchOut `
      -RedirectStandardError $plugin.WatchErr `
      -PassThru
    $started.Add($watch)
    Write-PidFile $plugin.WatchPidFile $watch.Id "$($plugin.Name) web watch"
    Write-Step "$($plugin.Name) web watch starting, pid $($watch.Id), logs: $($plugin.WatchOut)"
    $pending.Enqueue(@{ Plugin = $plugin; Process = $watch })
    if ($pending.Count -eq 2) {
      Wait-PluginBuild $pending.Dequeue()
    }
  }
  while ($pending.Count) { Wait-PluginBuild $pending.Dequeue() }
}

function Wait-PluginBuild($Job) {
  # The embedded index may be left over from a previous run. Wait for this
  # watch's first completed write before the backend snapshots plugin sources.
  $spec = $Job.Plugin
  $index = Join-Path $spec.EmbedDir 'index.js'
  Wait-DevReady $Job.Process $spec.Name {
    (Test-Path -LiteralPath $index -PathType Leaf) -and
      (Select-String -LiteralPath $spec.WatchOut -SimpleMatch 'built in ' -Quiet)
  } $spec.WatchErr
}

function Start-DevProcesses {
  Assert-Command "bun"
  Assert-Command "go"

  if ($Install) {
    Install-Deps
  }
  if ($Build) {
    Build-All
  } elseif (-not (Test-Path (Join-Path $WebDistEmbed "index.html"))) {
    Write-Step "embedded webdist is missing; building once"
    Build-All
  }
  Ensure-PluginDists

  if (-not (Test-PortFree 9517)) {
    throw "Port 9517 is already in use. Run: .\deploy\$EntryPoint stop -ForcePortStop"
  }
  if (-not (Test-PortFree $FrontendDevPort)) {
    throw "Port $FrontendDevPort is already in use. Run: .\deploy\$EntryPoint stop -ForcePortStop"
  }

  $runtimeConfig = Write-DevConfig
  $configArg = "`"$runtimeConfig`""
  Remove-Item -Force $BackendOut, $BackendErr, $FrontendOut, $FrontendErr -ErrorAction SilentlyContinue
  Build-BackendDevBinary
  $started = [Collections.Generic.List[Diagnostics.Process]]::new()
  try {
    Start-PluginWatchers
    Start-DevServers $configArg
  } catch {
    foreach ($child in $started) {
      if (-not $child.HasExited) { Stop-ProcessId $child.Id -Tree }
    }
    throw
  }
  Show-Status
}

function Start-DevServers([string]$ConfigArg) {
  $backend = Start-Process `
    -FilePath $BackendDevExe `
    -ArgumentList @("--config", $configArg) `
    -WorkingDirectory $BackendDir `
    -WindowStyle Hidden `
    -RedirectStandardOutput $BackendOut `
    -RedirectStandardError $BackendErr `
    -PassThru
  $started.Add($backend)
  Write-PidFile $BackendPidFile $backend.Id "backend"

  $frontend = Start-Process `
    -FilePath "pwsh" `
    -ArgumentList @("-NoLogo", "-NoProfile", "-Command", "bun run dev --port $FrontendDevPort --strictPort") `
    -WorkingDirectory $WebDir `
    -WindowStyle Hidden `
    -RedirectStandardOutput $FrontendOut `
    -RedirectStandardError $FrontendErr `
    -PassThru
  $started.Add($frontend)
  Write-PidFile $FrontendPidFile $frontend.Id "frontend"

  Write-Step "backend starting, pid $($backend.Id), logs: $BackendOut"
  Write-Step "frontend starting, pid $($frontend.Id), logs: $FrontendOut"
  Wait-DevListener $backend 9517 $BackendErr
  Wait-DevListener $frontend $FrontendDevPort $FrontendErr
}

function Show-Status {
  $rows = foreach ($port in $FrontendDevPort, 9517) {
    $listeners = Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue
    if ($listeners) {
      foreach ($listener in $listeners) {
        $proc = Get-Process -Id $listener.OwningProcess -ErrorAction SilentlyContinue
        [pscustomobject]@{
          Port = $port
          Status = "listening"
          PID = $listener.OwningProcess
          Process = $proc.ProcessName
          Address = $listener.LocalAddress
        }
      }
    } else {
      [pscustomobject]@{
        Port = $port
        Status = "free"
        PID = ""
        Process = ""
        Address = ""
      }
    }
  }

  $rows | Format-Table -AutoSize
  Write-Host "Frontend: http://localhost/"
  Write-Host "Backend:  http://127.0.0.1:9517"
  if (Test-Path $DevConfigFile) {
    Write-Host "Config:   $DevConfigFile"
  }
  Write-Host "Backend log:  $BackendOut"
  Write-Host "Frontend log: $FrontendOut"
  foreach ($plugin in $PluginSpecs) {
    $watchState = Read-PidFile $plugin.WatchPidFile
    $watchPid = if ($watchState) { $watchState.pid } else { "" }
    $devLoaded = if (Test-Path (Join-Path $plugin.WebDist "index.js")) { "web dist ok" } else { "web dist missing" }
    Write-Host "$($plugin.Name): $devLoaded, watch pid $watchPid, log: $($plugin.WatchOut)"
  }
}

# Local PostgreSQL is never inspected or managed for LAN, LXC or build.
function Assert-LocalPostgres {
  $image = (Get-ItemProperty -LiteralPath "HKLM:\SYSTEM\CurrentControlSet\Services\$ServiceName").ImagePath
  $serviceCommand = [regex]::Match($image, '^"(?<tool>[^"]+\\pg_ctl\.exe)"\s+runservice\b.*?\s-D\s+"(?<data>[^"]+)"', 'IgnoreCase')
  if (-not $serviceCommand.Success -or $serviceCommand.Groups['data'].Value -ne $PostgresData) {
    throw "$ServiceName does not point to the AirGate workspace data directory: $PostgresData"
  }
  $serviceCommand.Groups['tool'].Value
}

function Set-LocalPostgres([System.ServiceProcess.ServiceControllerStatus]$Status) {
  $service = Get-Service -Name $ServiceName
  if ($service.Status -eq $Status) { return }
  if ($Status -eq 'Running') {
    Start-Service -Name $ServiceName
  } else {
    Stop-Service -Name $ServiceName
  }
  $service.WaitForStatus($Status, [TimeSpan]::FromSeconds(60))
}

function Start-Dev {
  if (-not $UseLocalDatabase) { Start-DevProcesses; return }

  $alreadyRunning = (Get-Service -Name $ServiceName).Status -eq 'Running'
  Set-LocalPostgres Running
  try {
    Start-DevProcesses
  } catch {
    if (-not $alreadyRunning) { Set-LocalPostgres Stopped }
    throw
  }
}

function Stop-Dev {
  try {
    Stop-DevProcesses
  } finally {
    if ($UseLocalDatabase) { Set-LocalPostgres Stopped }
  }
}

function Invoke-Dev {
  $PluginSpecs = @(Get-AvailablePluginSpecs)
  Assert-Paths
  if ($Action -in @('start', 'restart', 'build')) {
    Ensure-Dirs
    Initialize-BuildEnvironment
  }

  switch ($Action) {
    'start'   { Start-Dev }
    'stop'    { Stop-Dev; Show-Status }
    'restart' { Stop-Dev; Start-Sleep -Seconds 1; Start-Dev }
    'status'  { Show-Status }
    'build'   {
      if ($Install) { Install-Deps }
      Build-All
    }
  }
}

if (-not $UseLocalDatabase -or $Action -eq 'build') {
  Invoke-Dev
  return
}

$pgCtl = Assert-LocalPostgres
if ($Action -eq 'status') {
  Get-Service -Name $ServiceName | Format-Table Name, Status -AutoSize
  Invoke-Dev
  return
}

# Hold a single exclusive lock across both phases of a local restart.
New-Item -ItemType Directory -Path $StateDir -Force | Out-Null
$lockPath = Join-Path $StateDir 'local-postgres.lock'
try {
  $operation = [IO.File]::Open($lockPath, 'OpenOrCreate', 'ReadWrite', 'None')
} catch [IO.IOException] {
  throw "Another local deployment command holds the lock: $lockPath"
}
try {
  if ($Db) {
    $databaseStatus = if ($Action -eq 'start') { 'Running' } else { 'Stopped' }
    Set-LocalPostgres $databaseStatus
    Get-Service -Name $ServiceName | Format-Table Name, Status -AutoSize
  } elseif ($Action -eq 'restore') {
    . (Join-Path $PSScriptRoot 'restore.local.ps1')
    Restore-LocalPostgres $WorkspaceRoot $PostgresData $pgCtl $ConfigFile
  } else {
    Invoke-Dev
  }
} finally {
  $operation.Dispose()
}
