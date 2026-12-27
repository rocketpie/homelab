#!/usr/bin/env pwsh
#Requires -Version 7

# Verifies that Edit-Vault.ps1 encrypts a plaintext vault.yml with the active
# vault password, runs the ansible-vault edit flow, and leaves the decrypted
# content unchanged. A no-op "nano" stub shadows the real editor so the
# ansible-vault edit test completes non-interactively.

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$script:repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$script:editVaultScript = Join-Path $script:repoRoot "Edit-Vault.ps1"

function Main {
    Test-AnsibleVault-Available
    Test-EditVault-EncryptsPlaintextAndPreservesContent
    Write-Host "verify-edit-vault-encrypt.ps1 passed"
}

function Test-AnsibleVault-Available {
    if (-not (Get-Command "ansible-vault" -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: 'ansible-vault' not found on PATH. Run this test inside the dev container."
    }
}

function Test-EditVault-EncryptsPlaintextAndPreservesContent {
    $workRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("edit-vault-" + [guid]::NewGuid().ToString("N"))
    $vaultDirectory = Join-Path $workRoot "inventory/host_vars/gateway1"
    $vaultPath = Join-Path $vaultDirectory "vault.yml"
    $toolsDirectory = Join-Path $workRoot "tools"
    $vaultPasswordFile = Join-Path $toolsDirectory "vault_pass.ps1"
    $fakeBin = Join-Path $workRoot "bin"
    $fakeNano = Join-Path $fakeBin "nano"
    $testPassword = "test-vault-password"
    $plaintext = @'
add_vpn_client_config: |
  secret: value
'@
    $previousPath = $env:PATH

    try {
        New-Item -ItemType Directory -Path $vaultDirectory -Force | Out-Null
        New-Item -ItemType Directory -Path $toolsDirectory -Force | Out-Null
        New-Item -ItemType Directory -Path $fakeBin -Force | Out-Null
        Copy-Item -LiteralPath $script:editVaultScript -Destination $workRoot

        # A no-op nano keeps the test non-interactive while still exercising the
        # encryption and ansible-vault edit flow.
        Set-Content -LiteralPath $fakeNano -Encoding utf8NoBOM -Value @'
#!/bin/sh
exit 0
'@
        & chmod 700 $fakeNano
        if ($LASTEXITCODE -ne 0) {
            throw "Failed to make the fake nano executable."
        }

        Set-Content -LiteralPath $vaultPasswordFile -Encoding utf8NoBOM -Value @"
#!/usr/bin/env pwsh
"$testPassword"
"@
        & chmod 700 $vaultPasswordFile
        if ($LASTEXITCODE -ne 0) {
            throw "Failed to make the vault password file executable."
        }

        Set-Content -LiteralPath $vaultPath -Encoding utf8NoBOM -Value $plaintext

        $env:PATH = "$fakeBin$([System.IO.Path]::PathSeparator)$previousPath"
        & pwsh -NoProfile (Join-Path $workRoot "Edit-Vault.ps1") gateway1
        if ($LASTEXITCODE -ne 0) {
            throw "Edit-Vault.ps1 exited with code $LASTEXITCODE for a plaintext vault."
        }

        $firstLine = Get-Content -LiteralPath $vaultPath -TotalCount 1
        if ($firstLine -notlike '$ANSIBLE_VAULT;*') {
            throw "Edit-Vault.ps1 did not encrypt the plaintext vault. First line: $firstLine"
        }

        $decrypted = @(& ansible-vault view $vaultPath --vault-password-file $vaultPasswordFile) -join "`n"
        if ($LASTEXITCODE -ne 0) {
            throw "ansible-vault view failed with exit code $LASTEXITCODE."
        }
        if ($decrypted.TrimEnd() -ne $plaintext.TrimEnd()) {
            throw "Encrypted vault content changed.`nExpected:`n$plaintext`nActual:`n$decrypted"
        }
    }
    finally {
        $env:PATH = $previousPath
        Remove-Item -LiteralPath $workRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
}

Main
