#!/usr/bin/env pwsh
#Requires -Version 7

[CmdletBinding(DefaultParameterSetName = "Help")]
param(
    [Parameter(ParameterSetName = "Edit", Mandatory, Position = 1)]
    [ArgumentCompleter({
            param($commandName, $parameterName, $wordToComplete, $commandAst, $fakeBoundParameters)

            $repoRoot = $PSScriptRoot
            if ([string]::IsNullOrWhiteSpace($repoRoot)) { return }

            $names = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::Ordinal)
            Get-ChildItem -LiteralPath $repoRoot -Recurse -File -Filter "vault.yml" -ErrorAction SilentlyContinue |
            ForEach-Object { [void]$names.Add($_.Directory.Name) }

            $inventoryHelper = Join-Path $repoRoot "tools/Read-Inventory.ps1"
            if (Test-Path -LiteralPath $inventoryHelper -PathType Leaf) {
                foreach ($hostName in @(& $inventoryHelper)) {
                    [void]$names.Add([string]$hostName)
                }
            }

            $names |
            Where-Object { $_ -like "$wordToComplete*" } |
            Sort-Object
        })]
    [string]$Vault,

    [Parameter(ParameterSetName = "Help")]
    [switch]$Help
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

Set-Variable -Scope Script -Name 'vaultPasswordScript' -Value (Join-Path $PSScriptRoot "tools/vault_pass.ps1")
Set-Variable -Scope Script -Name 'vaultTempDirectory' -Value "/dev/shm"

function Write-Help {
    Write-Host "Usage:"
    Write-Host "  pwsh Edit-Vault.ps1 <vault-name>"
    Write-Host ""
    Write-Host "Arguments:"
    Write-Host "  <vault-name>           Parent directory name of a host or vault.yml, e.g. restic1, gateway1 etc."
    Write-Host "                         (tab-completion lists all vaults and hosts)"
    Write-Host ""
    Write-Host "Automatically:"
    Write-Host " - uses tools/vault_pass.ps1."
    Write-Host " - encrypts plaintext vault.yml files."
    Write-Host " - uses '# vault.yml:' template comments to init missing vault.yml files."
    Write-Host " - uses ANSIBLE_LOCAL_TEMP and TMPDIR to ensure the editor's plaintext copy stays on tmpfs."
    Write-Host ""
    Write-Host "Activate an environment on the container host first:"
    Write-Host "  pwsh Set-Environment.ps1 -Environment <name>"
}

function Main {
    switch ($PSCmdlet.ParameterSetName) {
        default {
            Write-Help
        }
        "Help" {
            Write-Help
        }
        "Edit" {
            Invoke-VaultEdit -VaultPath $Vault
        }
    }
}

function Invoke-VaultEdit([string]$VaultPath) {
    Require-Command "ansible-vault"

    $resolvedVaultPath = Resolve-VaultPath $VaultPath
    Ensure-ActiveVaultPassword
    Assert-TmpfsDirectory $vaultTempDirectory

    if (-not (Test-Path -LiteralPath $resolvedVaultPath -PathType Leaf)) {
        Initialize-VaultFile $resolvedVaultPath
    }
    elseif (-not (Test-EncryptedVault $resolvedVaultPath)) {
        Protect-PlaintextVault $resolvedVaultPath
    }

    # ansible-vault writes the decrypted editor copy under ANSIBLE_LOCAL_TEMP,
    # not TMPDIR. Set both so Ansible and the editor stay on tmpfs.
    $previousLocalTemp = $env:ANSIBLE_LOCAL_TEMP
    $previousTmpDir = $env:TMPDIR
    $previousEditor = $env:EDITOR
    try {
        $env:ANSIBLE_LOCAL_TEMP = $vaultTempDirectory
        $env:TMPDIR = $vaultTempDirectory
        $env:EDITOR = 'nano'
        & ansible-vault edit $resolvedVaultPath --vault-password-file $vaultPasswordScript
        if ($LASTEXITCODE -ne 0) {
            throw "ansible-vault edit failed with exit code $LASTEXITCODE"
        }
    }
    finally {
        Restore-EnvironmentVariable "ANSIBLE_LOCAL_TEMP" $previousLocalTemp
        Restore-EnvironmentVariable "TMPDIR" $previousTmpDir
        Restore-EnvironmentVariable "EDITOR" $previousEditor
    }
}

function Test-EncryptedVault([string]$Path) {
    $firstLine = Get-Content -LiteralPath $Path -TotalCount 1
    return $firstLine -like '$ANSIBLE_VAULT;*'
}

function Initialize-VaultFile([string]$Path) {
    $relativePath = [System.IO.Path]::GetRelativePath($PSScriptRoot, $Path)
    $vaultDirectory = Split-Path -Parent $Path
    New-Item -ItemType Directory -Path $vaultDirectory -Force | Out-Null

    $templateContent = Get-VaultTemplateContent -VaultDirectory $vaultDirectory
    if ($null -eq $templateContent) {
        $templateContent = ""
    }

    $encryptedLines = @($templateContent | & ansible-vault encrypt --vault-password-file $vaultPasswordScript --encrypt-vault-id default --output=-)
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to encrypt new vault '$relativePath'."
    }
    if ($encryptedLines.Count -eq 0) {
        throw "ansible-vault returned no encrypted content for '$relativePath'."
    }

    Set-Content -LiteralPath $Path -Encoding utf8NoBOM -Value $encryptedLines
    Write-Host "Created encrypted vault '$relativePath'."
}

function Get-VaultTemplateContent([string]$VaultDirectory) {
    $targetFiles = @(
        Get-ChildItem -LiteralPath $VaultDirectory -File -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -ne "vault.yml" -and $_.Extension -in @(".yml", ".yaml") } |
        Sort-Object FullName
    )

    foreach ($targetFile in $targetFiles) {
        $targetLines = [string[]](Get-Content -LiteralPath $targetFile.FullName)
        $markerIndex = -1
        for ($lineIndex = 0; $lineIndex -lt $targetLines.Length; $lineIndex++) {
            if ($targetLines[$lineIndex].Trim() -eq "# vault.yml:") {
                $markerIndex = $lineIndex
                break
            }
        }
        if ($markerIndex -lt 0) {
            continue
        }
        if ($markerIndex -ge ($targetLines.Length - 1)) {
            return ""
        }

        $templateLines = foreach ($line in $targetLines[($markerIndex + 1)..($targetLines.Length - 1)]) {
            if ($line -match '^\s*# ?(.*)$') {
                $Matches[1]
            }
            else {
                $line
            }
        }
        return ($templateLines -join "`n").TrimEnd()
    }

    return $null
}

function Protect-PlaintextVault([string]$Path) {
    $relativePath = [System.IO.Path]::GetRelativePath($PSScriptRoot, $Path)
    Write-Warning "Vault file '$relativePath' is not encrypted. Encrypting it with the active vault password before editing."

    $encryptedLines = @(& ansible-vault encrypt $Path --vault-password-file $vaultPasswordScript --encrypt-vault-id default --output=-)
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to encrypt '$relativePath'."
    }
    if ($encryptedLines.Count -eq 0) {
        throw "ansible-vault returned no encrypted content for '$relativePath'."
    }

    Set-Content -LiteralPath $Path -Encoding utf8NoBOM -Value $encryptedLines
}

function Assert-TmpfsDirectory([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path -PathType Container)) {
        throw "Vault temp directory not found: $Path"
    }

    if (-not (Get-Command "stat" -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: 'stat' not found on PATH."
    }

    $fileSystemType = (& stat -f -c %T $Path).Trim()
    if ($LASTEXITCODE -ne 0) {
        throw "Could not determine the filesystem type of '$Path'."
    }
    if ($fileSystemType -ne "tmpfs") {
        throw "Vault temp directory '$Path' is not tmpfs (detected '$fileSystemType'). Refusing to leave the decrypted editor copy on persistent storage."
    }
}

function Restore-EnvironmentVariable([string]$Name, $Value) {
    if ($null -eq $Value) {
        Remove-Item -Path "Env:$Name" -ErrorAction SilentlyContinue
    }
    else {
        Set-Item -Path "Env:$Name" -Value $Value
    }
}

function Resolve-VaultPath([string]$Name) {
    if ([string]::IsNullOrWhiteSpace($Name)) {
        throw "No vault name specified."
    }

    $vaultFiles = @(
        Get-ChildItem -LiteralPath $PSScriptRoot -Recurse -File -Filter "vault.yml" -ErrorAction SilentlyContinue |
        Sort-Object FullName
    )

    $matches = @($vaultFiles | Where-Object { $_.Directory.Name -eq $Name })
    if ($matches.Count -eq 1) {
        return $matches[0].FullName
    }
    if ($matches.Count -gt 1) {
        $paths = ($matches | ForEach-Object {
                [System.IO.Path]::GetRelativePath($PSScriptRoot, $_.FullName)
            }) -join "`n  "
        throw "Vault name '$Name' is ambiguous. Use one of these paths:`n  $paths"
    }

    $inventoryHost = @(Get-InventoryHostNames | Where-Object { $_ -eq $Name }) | Select-Object -First 1
    if ($null -ne $inventoryHost) {
        return Join-Path $PSScriptRoot "inventory/host_vars/$inventoryHost/vault.yml"
    }

    # Also accept a repository-relative or absolute path when a parent name is
    # ambiguous or when the caller already knows the path.
    $candidatePath = if ([System.IO.Path]::IsPathRooted($Name)) {
        $Name
    }
    else {
        Join-Path $PSScriptRoot $Name
    }

    if (Test-Path -LiteralPath $candidatePath -PathType Leaf) {
        $resolvedPath = (Resolve-Path -LiteralPath $candidatePath).Path
        if ([System.IO.Path]::GetFileName($resolvedPath) -ne "vault.yml") {
            throw "Not a vault file: $Name (expected a file named vault.yml)"
        }

        $relativePath = [System.IO.Path]::GetRelativePath($PSScriptRoot, $resolvedPath)
        $parentPrefix = "..$([System.IO.Path]::DirectorySeparatorChar)"
        if ([System.IO.Path]::IsPathRooted($relativePath) -or $relativePath -eq ".." -or $relativePath.StartsWith($parentPrefix)) {
            throw "Vault file must be inside the repository: $Name"
        }

        return $resolvedPath
    }

    $availableNames = (@(
            $vaultFiles | ForEach-Object { $_.Directory.Name }
            Get-InventoryHostNames
        ) | Select-Object -Unique) -join ", "
    throw "Unknown vault or host '$Name'. Available names: $availableNames"
}

function Get-InventoryHostNames {
    $inventoryHelper = Join-Path $PSScriptRoot "tools/Read-Inventory.ps1"
    if (-not (Test-Path -LiteralPath $inventoryHelper -PathType Leaf)) {
        return @()
    }

    return @(& $inventoryHelper)
}

function Ensure-ActiveVaultPassword {
    & $vaultPasswordScript | Out-Null
}

function Require-Command([string]$Name) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: '$Name' not found on PATH. Run this script inside the dev container."
    }
}

Main
