#!/usr/bin/env pwsh
#Requires -Version 7

# Verifies that Edit-Vault.ps1 encrypts a plaintext vault.yml with the active
# vault password, runs the ansible-vault edit flow, leaves the decrypted content
# unchanged, and creates missing inventory host vaults (from the host's vault
# template comment or empty). A no-op "nano" stub shadows the real editor so
# the ansible-vault edit test completes non-interactively.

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
        Copy-Item -LiteralPath (Join-Path $script:repoRoot "tools/Read-Inventory.ps1") -Destination $toolsDirectory

        Set-Content -LiteralPath (Join-Path $workRoot "inventory/hosts.yml") -Encoding utf8NoBOM -Value @'
all:
  children:
    vm:
      hosts:
        gateway1:
        admin1:
        n2:
'@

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

        $templateHostDirectory = Join-Path $workRoot "inventory/host_vars/admin1"
        $templateVaultPath = Join-Path $templateHostDirectory "vault.yml"
        $expectedTemplateContent = (@'
add_secret: "SECRET_VALUE_HERE"
add_nested:
  key: "SECRET_VALUE_HERE"
'@).TrimEnd()
        New-Item -ItemType Directory -Path $templateHostDirectory -Force | Out-Null
        Set-Content -LiteralPath (Join-Path $templateHostDirectory "host.yml") -Encoding utf8NoBOM -Value @'
# vault.yml:
# add_secret: "SECRET_VALUE_HERE"
# add_nested:
#   key: "SECRET_VALUE_HERE"
'@

        & pwsh -NoProfile (Join-Path $workRoot "Edit-Vault.ps1") admin1
        if ($LASTEXITCODE -ne 0) {
            throw "Edit-Vault.ps1 exited with code $LASTEXITCODE when creating a missing host vault."
        }

        if (-not (Test-Path -LiteralPath $templateVaultPath -PathType Leaf)) {
            throw "Edit-Vault.ps1 did not create the missing host vault."
        }
        $firstLine = Get-Content -LiteralPath $templateVaultPath -TotalCount 1
        if ($firstLine -notlike '$ANSIBLE_VAULT;*') {
            throw "Created host vault is not encrypted. First line: $firstLine"
        }
        $decrypted = @(& ansible-vault view $templateVaultPath --vault-password-file $vaultPasswordFile) -join "`n"
        if ($LASTEXITCODE -ne 0) {
            throw "ansible-vault view failed with exit code $LASTEXITCODE for the created host vault."
        }
        if ($decrypted.TrimEnd() -ne $expectedTemplateContent) {
            throw "Created host vault did not use the host template comment.`nExpected:`n$expectedTemplateContent`nActual:`n$decrypted"
        }

        $emptyVaultPath = Join-Path $workRoot "inventory/host_vars/n2/vault.yml"
        & pwsh -NoProfile (Join-Path $workRoot "Edit-Vault.ps1") n2
        if ($LASTEXITCODE -ne 0) {
            throw "Edit-Vault.ps1 exited with code $LASTEXITCODE when creating a host vault without a template."
        }
        if (-not (Test-Path -LiteralPath $emptyVaultPath -PathType Leaf)) {
            throw "Edit-Vault.ps1 did not create the missing host vault without a template."
        }
        $firstLine = Get-Content -LiteralPath $emptyVaultPath -TotalCount 1
        if ($firstLine -notlike '$ANSIBLE_VAULT;*') {
            throw "Created empty host vault is not encrypted. First line: $firstLine"
        }
    }
    finally {
        $env:PATH = $previousPath
        Remove-Item -LiteralPath $workRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
}

Main
