param(
  [ValidateSet("start", "stop", "restart", "status", "build")]
  [string]$Action = "start",

  [switch]$Build,
  [switch]$Install,
  [switch]$ForcePortStop
)

$ErrorActionPreference = "Stop"

# Share the dev process lifecycle; only the configuration source differs.
& (Join-Path $PSScriptRoot "dev.lan.ps1") @PSBoundParameters -EntryPoint 'dev.lxc.ps1' `
  -ConfigFile (Join-Path $PSScriptRoot "..\backend\config.lxc.yaml")
