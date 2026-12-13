param(
  [ValidateSet('start', 'stop', 'restart', 'status', 'build')]
  [string]$Action = 'start',
  [switch]$Build,
  [switch]$Install,
  [switch]$ForcePortStop
)

if ($args.Count) { throw "Unexpected argument: $($args[0])" }
& (Join-Path $PSScriptRoot 'dev.ps1') -DevMode lxc @PSBoundParameters
