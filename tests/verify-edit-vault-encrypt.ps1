#!/usr/bin/env pwsh
#Requires -Version 7

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$script:repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$script:editVaultScript = Join-Path $script:repoRoot "Edit-Vault.ps1"
$script:testPassword = "test-vault-password"

function Main {
    Test-AnsibleVault-Available
    Test-EditVault-EncryptsPlaintextVault
    Test-EditVault-CreatesVaultFromTemplateComment
    Test-EditVault-CreatesEmptyVaultWithoutTemplate
    Write-Host "verify-edit-vault-encrypt.ps1 passed"
}

function Test-AnsibleVault-Available {
    if (-not (Get-Command "ansible-vault" -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: 'ansible-vault' not found on PATH. Run this test inside the dev container."
    }
}

function Test-EditVault-EncryptsPlaintextVault {
    $context = New-EditVaultTestContext
    try {
        $vaultDirectory = Join-Path $context.WorkRoot "inventory/host_vars/gateway1"
        $vaultPath = Join-Path $vaultDirectory "vault.yml"
        $plaintext = @'
add_vpn_client_config: |
  secret: value
'@

        New-Item -ItemType Directory -Path $vaultDirectory -Force | Out-Null
        Set-Content -LiteralPath $vaultPath -Encoding utf8NoBOM -Value $plaintext

        Invoke-EditVault -Context $context -Name "gateway1"

        Assert-EncryptedVault -Path $vaultPath -Message "Edit-Vault.ps1 did not encrypt the plaintext vault."
        Assert-DecryptedVaultEquals `
            -Path $vaultPath `
            -VaultPasswordFile $context.VaultPasswordFile `
            -Expected $plaintext `
            -Message "Encrypted vault content changed."
    }
    finally {
        Remove-EditVaultTestContext -Context $context
    }
}

function Test-EditVault-CreatesVaultFromTemplateComment {
    $context = New-EditVaultTestContext
    try {
        $vaultDirectory = Join-Path $context.WorkRoot "inventory/host_vars/admin1"
        $vaultPath = Join-Path $vaultDirectory "vault.yml"
        $expectedTemplateContent = (@'
add_secret: "SECRET_VALUE_HERE"
add_nested:
  key: "SECRET_VALUE_HERE"
add_block: | # vault-redact: template
  [segment]
  first = SECRET_VALUE_HERE
  second = SECRET_VALUE_HERE
'@).TrimEnd()

        New-Item -ItemType Directory -Path $vaultDirectory -Force | Out-Null
        Set-Content -LiteralPath (Join-Path $vaultDirectory "host.yml") -Encoding utf8NoBOM -Value @'
# vault.yml:
# add_secret: "SECRET_VALUE_HERE"
# add_nested:
#   key: "SECRET_VALUE_HERE"
# add_block: | # vault-redact: template
#   [segment]
#   first = SECRET_VALUE_HERE
#   second = SECRET_VALUE_HERE
'@

        Invoke-EditVault -Context $context -Name "admin1"

        if (-not (Test-Path -LiteralPath $vaultPath -PathType Leaf)) {
            throw "Edit-Vault.ps1 did not create the missing host vault."
        }
        Assert-EncryptedVault -Path $vaultPath -Message "Created host vault is not encrypted."
        Assert-DecryptedVaultEquals `
            -Path $vaultPath `
            -VaultPasswordFile $context.VaultPasswordFile `
            -Expected $expectedTemplateContent `
            -Message "Created host vault did not use the host template comment."
    }
    finally {
        Remove-EditVaultTestContext -Context $context
    }
}

function Test-EditVault-CreatesEmptyVaultWithoutTemplate {
    $context = New-EditVaultTestContext
    try {
        $vaultPath = Join-Path $context.WorkRoot "inventory/host_vars/n2/vault.yml"

        Invoke-EditVault -Context $context -Name "n2"

        if (-not (Test-Path -LiteralPath $vaultPath -PathType Leaf)) {
            throw "Edit-Vault.ps1 did not create the missing host vault without a template."
        }
        Assert-EncryptedVault -Path $vaultPath -Message "Created empty host vault is not encrypted."
        Assert-DecryptedVaultEquals `
            -Path $vaultPath `
            -VaultPasswordFile $context.VaultPasswordFile `
            -Expected "" `
            -Message "Created host vault without a template should be empty."
    }
    finally {
        Remove-EditVaultTestContext -Context $context
    }
}

function New-EditVaultTestContext {
    $workRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("edit-vault-" + [guid]::NewGuid().ToString("N"))
    $toolsDirectory = Join-Path $workRoot "tools"
    $fakeBin = Join-Path $workRoot "bin"
    $fakeNano = Join-Path $fakeBin "nano"
    $vaultPasswordFile = Join-Path $toolsDirectory "vault_pass.ps1"
    $originalPath = $env:PATH

    New-Item -ItemType Directory -Path $workRoot -Force | Out-Null
    New-Item -ItemType Directory -Path (Join-Path $workRoot "inventory") -Force | Out-Null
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
"$script:testPassword"
"@
    & chmod 700 $vaultPasswordFile
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to make the vault password file executable."
    }

    return [pscustomobject]@{
        WorkRoot          = $workRoot
        FakeBin           = $fakeBin
        VaultPasswordFile = $vaultPasswordFile
        OriginalPath      = $originalPath
    }
}

function Remove-EditVaultTestContext {
    param(
        [Parameter(Mandatory)]
        $Context
    )

    $env:PATH = $Context.OriginalPath
    Remove-Item -LiteralPath $Context.WorkRoot -Recurse -Force -ErrorAction SilentlyContinue
}

function Invoke-EditVault {
    param(
        [Parameter(Mandatory)]
        $Context,
        [Parameter(Mandatory)]
        [string]$Name
    )

    $env:PATH = "$($Context.FakeBin)$([System.IO.Path]::PathSeparator)$($Context.OriginalPath)"
    # The plaintext fixture intentionally triggers Edit-Vault's encryption warning.
    $editVaultScript = Join-Path $Context.WorkRoot "Edit-Vault.ps1"
    $escapedScript = $editVaultScript -replace "'", "''"
    $escapedName = $Name -replace "'", "''"
    & pwsh -NoProfile -Command "`$WarningPreference = 'SilentlyContinue'; & '$escapedScript' '$escapedName'"
    if ($LASTEXITCODE -ne 0) {
        throw "Edit-Vault.ps1 exited with code $LASTEXITCODE for '$Name'."
    }
}

function Assert-EncryptedVault {
    param(
        [Parameter(Mandatory)]
        [string]$Path,
        [Parameter(Mandatory)]
        [string]$Message
    )

    $firstLine = Get-Content -LiteralPath $Path -TotalCount 1
    if ($firstLine -notlike '$ANSIBLE_VAULT;*') {
        throw "$Message First line: $firstLine"
    }
}

function Assert-DecryptedVaultEquals {
    param(
        [Parameter(Mandatory)]
        [string]$Path,
        [Parameter(Mandatory)]
        [string]$VaultPasswordFile,
        [Parameter(Mandatory)]
        [AllowEmptyString()]
        [string]$Expected,
        [Parameter(Mandatory)]
        [string]$Message
    )

    $decrypted = @(& ansible-vault view $Path --vault-password-file $VaultPasswordFile) -join "`n"
    if ($LASTEXITCODE -ne 0) {
        throw "ansible-vault view failed with exit code $LASTEXITCODE for '$Path'."
    }
    if ($decrypted.TrimEnd() -ne $Expected.TrimEnd()) {
        throw "$Message`nExpected:`n$Expected`nActual:`n$decrypted"
    }
}

Main
