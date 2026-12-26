#!/usr/bin/env pwsh
#Requires -Version 7

[CmdletBinding()]
param(
    [string]$Path
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

if ([string]::IsNullOrWhiteSpace($Path)) {
    $Path = Join-Path (Split-Path -Parent $PSScriptRoot) "inventory/hosts.yml"
}
if (-not (Test-Path -LiteralPath $Path)) {
    throw "Inventory not found: $Path"
}

$names = [System.Collections.Generic.HashSet[string]]::new()
$hostEntryIndent = -1
foreach ($line in Get-Content -LiteralPath $Path) {
    if ($line -match '^(\s*)hosts:\s*$') {
        $hostEntryIndent = $Matches[1].Length + 2
        continue
    }
    if ($hostEntryIndent -lt 0) {
        continue
    }

    $indent = $line.Length - $line.TrimStart().Length
    $trimmed = $line.Trim()
    if ($indent -eq $hostEntryIndent -and $trimmed -match '^([A-Za-z0-9_.-]+):\s*$') {
        [void]$names.Add($Matches[1])
        continue
    }
    if ($trimmed.Length -gt 0 -and $indent -lt $hostEntryIndent) {
        $hostEntryIndent = -1
    }
}

return @($names | Sort-Object)
