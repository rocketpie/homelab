#!/usr/bin/env pwsh
#Requires -Version 7

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$script:repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$script:inventoryPath = Join-Path $script:repoRoot "inventory/hosts.yml"
$script:playbookPath = Join-Path $script:repoRoot "playbooks/add-public-gateway.yml"

function Main {
    Test-RequiredCommands-Available
    Test-LegacyAnsibleKeyMaterial-Absent
    Test-ToolVersions-Available
    Test-AnsibleCollections-Present
    Test-AnsiblePython-PyYamlAvailable
    Test-RequiredPaths-Present
    Test-Inventory-Parses
    Test-PublicGatewayPlaybook-SyntaxValid

    Write-Host "devcontainer verification passed"
}

function Test-RequiredCommands-Available {
    foreach ($command in @(
            "ansible-playbook",
            "ansible-lint",
            "ansible-vault",
            "go",
            "curl",
            "dig",
            "sshpass",
            "xorriso")) {
        Assert-Command $command
    }
}

function Test-LegacyAnsibleKeyMaterial-Absent {
    $inventoryRoot = Join-Path $script:repoRoot "inventory"
    $pattern = '\.ssh/(ansible|id_ed25519)|ssh-(ed25519|rsa)\s+\S+\s+ansible(\s|"|$)'
    $hits = @(
        Get-ChildItem -LiteralPath $inventoryRoot -Recurse -File |
        Select-String -Pattern $pattern
    )
    if ($hits.Count -gt 0) {
        $details = ($hits | ForEach-Object {
                "$($_.Path):$($_.LineNumber): $($_.Line.Trim())"
            }) -join "`n"
        throw "Inventory contains legacy Ansible key material:`n$details"
    }

    Write-Host "[ok] inventory has no legacy Ansible key material"
}

function Test-ToolVersions-Available {
    Write-Host "[ok] $(& ansible-playbook --version | Select-Object -First 1)"
    Write-Host "[ok] $(& go version)"
}

function Test-AnsibleCollections-Present {
    $collectionsPath = $env:ANSIBLE_COLLECTIONS_PATH
    if ([string]::IsNullOrWhiteSpace($collectionsPath)) {
        throw "ANSIBLE_COLLECTIONS_PATH is not set."
    }

    foreach ($collection in @(
            "community/general",
            "community/proxmox",
            "ansible/posix")) {
        Assert-Path (Join-Path $collectionsPath "ansible_collections/$collection")
    }
}

function Test-AnsiblePython-PyYamlAvailable {
    $python = $env:ANSIBLE_PYTHON
    if ([string]::IsNullOrWhiteSpace($python)) {
        throw "ANSIBLE_PYTHON is not set."
    }

    if (-not (Test-Path -LiteralPath $python)) {
        throw "ANSIBLE_PYTHON does not exist: $python"
    }

    & $python -c "import yaml; print('PyYAML available')"
    if ($LASTEXITCODE -ne 0) {
        throw "Python at $python cannot import yaml."
    }
}

function Test-RequiredPaths-Present {
    Assert-Path $script:inventoryPath
    Assert-Path $script:playbookPath
}

function Test-Inventory-Parses {
    & ansible-inventory -i $script:inventoryPath --graph | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "ansible-inventory failed for $script:inventoryPath"
    }
    Write-Host "[ok] inventory parses"
}

function Test-PublicGatewayPlaybook-SyntaxValid {
    & ansible-playbook -i $script:inventoryPath $script:playbookPath --syntax-check | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "ansible-playbook --syntax-check failed for $script:playbookPath"
    }
    Write-Host "[ok] add-public-gateway.yml syntax"
}

function Assert-Command([string]$Name) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: '$Name' not found on PATH."
    }

    Write-Host "[ok] $Name"
}

function Assert-Path([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) {
        throw "Missing path: $Path"
    }

    Write-Host "[ok] $Path"
}

Main
