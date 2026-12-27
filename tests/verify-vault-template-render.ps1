#!/usr/bin/env pwsh
#Requires -Version 7

# Verifies that tools/render-vault-template.py preserves blank lines and block
# scalar style while replacing secret values with placeholders.

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$script:repoRoot = Join-Path $PSScriptRoot ".."
$script:python = if ($env:ANSIBLE_PYTHON) {
    $env:ANSIBLE_PYTHON
}
else {
    "python3"
}
$script:renderer = Join-Path $script:repoRoot "tools/render-vault-template.py"

function Main {
    Test-Python-Available
    Test-VaultTemplateRenderer-PreservesBlankLinesAndBlockScalarStyle
    Write-Host "verify-vault-template-render.ps1 passed"
}

function Test-Python-Available {
    if (-not (Test-Path -LiteralPath $script:python) -and -not (Get-Command $script:python -ErrorAction SilentlyContinue)) {
        throw "Python not found. Run this test inside the dev container."
    }
}

function Test-VaultTemplateRenderer-PreservesBlankLinesAndBlockScalarStyle {
    $inputText = @'
host_user_passwords:
  networker: super-secret

add_vpn_client_config: |
  [Interface]
  PrivateKey = top-secret

  [Peer]
  PublicKey = other-secret

add_restic_server_htpasswd_entries:
  - user: archivar
    password: restic-secret
'@

    $expected = @'
host_user_passwords:
  networker: "SECRET_VALUE_HERE"

add_vpn_client_config: |
  SECRET_VALUE_HERE

add_restic_server_htpasswd_entries:
  - user: archivar
    password: "SECRET_VALUE_HERE"
'@

    $expected = $expected.TrimEnd("`r", "`n")
    $actual = @($inputText | & $script:python $script:renderer) -join "`n"
    if ($LASTEXITCODE -ne 0) {
        throw "Renderer exited with code $LASTEXITCODE"
    }

    Assert-Equal -Actual $actual -Expected $expected -Message "Vault template renderer should preserve blank lines and block scalar style."
}

function Assert-Equal {
    param(
        [string]$Actual,
        [string]$Expected,
        [string]$Message
    )

    if ($Actual -ceq $Expected) {
        return
    }

    throw "$Message`nExpected:`n$Expected`nActual:`n$Actual"
}

Main
