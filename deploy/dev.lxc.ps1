param(
  [ValidateSet("start", "stop", "restart", "status", "build")]
  [string]$Action = "start",

  [switch]$Build,
  [switch]$Install,
  [switch]$ForcePortStop
)

$ErrorActionPreference = "Stop"

# Share the dev process lifecycle; only the configuration source differs.
& (Join-Path $PSScriptRoot "dev.ps1") @PSBoundParameters `
  -ConfigFile (Join-Path $PSScriptRoot "..\backend\config.lxc.yaml")
