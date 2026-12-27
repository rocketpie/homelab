#!/usr/bin/env pwsh
#Requires -Version 7

[CmdletBinding(DefaultParameterSetName = "Help")]
param(
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$ansiblePython = $env:ANSIBLE_PYTHON

Set-Variable -Scope Script -Name 'vaultPasswordScript' -Value (Join-Path $PSScriptRoot "tools/vault_pass.ps1")
Set-Variable -Scope Script -Name 'vaultTemplateRendererScript' -Value (Join-Path $PSScriptRoot "tools/render-vault-template.py")

function Main {
    Assert-DevContainerRuntime
    & $vaultPasswordScript | Out-Null # ensure vault password is available in the dev container
    Sync-VaultTemplateComments
    Invoke-PlaybookSyntaxChecks
    Invoke-ResticInventoryChecks
    Invoke-VpnClientDnsChecks
    Invoke-InventoryPlaceholderChecks
    Invoke-Tests

    $vaultExcludes = Get-ChildItem -Path $PSScriptRoot -Recurse -Filter "vault.yml" -File |
    ForEach-Object {
        [System.IO.Path]::GetRelativePath($PSScriptRoot, $_.FullName)
    } |
    Sort-Object

    # TODO: now that we have the vault password available in the runtime, can't we run ansible lint on the vault files as well?
    $ansibleLintArgs = @()
    foreach ($vaultExclude in $vaultExcludes) {
        $ansibleLintArgs += "--exclude"
        $ansibleLintArgs += $vaultExclude
    }
    $ansibleLintArgs += $PSScriptRoot

    Write-Host "Running ansible-lint..."
    & ansible-lint @ansibleLintArgs
    if ($LASTEXITCODE -ne 0) {
        throw "ansible-lint failed with exit code $LASTEXITCODE"
    }
}

function Get-RelativeRepoPath([string]$Path) {
    return [System.IO.Path]::GetRelativePath($PSScriptRoot, $Path)
}

function Invoke-PlaybookSyntaxChecks {
    $inventory = Join-Path $PSScriptRoot "inventory/hosts.yml"
    $playbookRoot = Join-Path $PSScriptRoot "playbooks"
    $playbooks = Get-ChildItem -LiteralPath $playbookRoot -Filter "*.yml" -File | Sort-Object Name

    foreach ($playbook in $playbooks) {
        $relativePath = Get-RelativeRepoPath -Path $playbook.FullName
        Write-Host "Checking syntax: $relativePath"
        & ansible-playbook -i $inventory $playbook.FullName --syntax-check
        if ($LASTEXITCODE -ne 0) {
            throw "ansible-playbook --syntax-check failed for $relativePath"
        }
    }
}

function Invoke-Tests {
    Write-Host "Checking markdown links..."
    & (Join-Path $PSScriptRoot "tests/verify-markdown-links.ps1")

    Write-Host "Checking run.ps1 target selection..."
    & (Join-Path $PSScriptRoot "tests/verify-run-target-selection.ps1")

    Write-Host "Checking vault template renderer..."
    & (Join-Path $PSScriptRoot "tests/verify-vault-template-render.ps1")

    Write-Host "Checking Edit-Vault encryption..."
    & (Join-Path $PSScriptRoot "tests/verify-edit-vault-encrypt.ps1")

    Write-Host "Checking public deploy script..."
    & (Join-Path $PSScriptRoot "tests/verify-public-deploy-script.ps1")

    Write-Host "Checking public gateway configuration..."
    & (Join-Path $PSScriptRoot "tests/verify-public-gateway-config.ps1")
}

function Invoke-InventoryPlaceholderChecks {
    Write-Host "Checking inventory vars for example placeholders..."
    $inventoryRoot = Join-Path $PSScriptRoot "inventory"
    $yamlFiles = Get-ChildItem -LiteralPath $inventoryRoot -Recurse -File -Include *.yml,*.yaml | Sort-Object FullName
    $foundPlaceholder = $false

    foreach ($yamlFile in $yamlFiles) {
        $relativePath = Get-RelativeRepoPath -Path $yamlFile.FullName
        $lineNumber = 0
        foreach ($line in (Get-CheckedYamlLines -Path $yamlFile.FullName)) {
            $lineNumber++
            if ((Remove-YamlComment -Line $line) -notmatch '(?i)example') {
                continue
            }
            $foundPlaceholder = $true
            Write-Warning "${relativePath}:${lineNumber}: inventory var contains 'example': $($line.Trim())"
        }
    }

    if (-not $foundPlaceholder) {
        Write-Host "[ok] inventory vars have no example placeholders"
    }
}

function Get-CheckedYamlLines([string]$Path) {
    $firstLine = Get-Content -LiteralPath $Path -TotalCount 1
    if ($firstLine -like '$ANSIBLE_VAULT;*') {
        $decryptedLines = & ansible-vault view $Path --vault-password-file $vaultPasswordScript
        if ($LASTEXITCODE -ne 0) {
            throw "Failed to decrypt $(Get-RelativeRepoPath -Path $Path) for placeholder check."
        }
        return @($decryptedLines)
    }
    return @(Get-Content -LiteralPath $Path)
}

function Remove-YamlComment([string]$Line) {
    $inSingleQuote = $false
    $inDoubleQuote = $false
    for ($index = 0; $index -lt $Line.Length; $index++) {
        $character = $Line[$index]
        if ($character -eq "'" -and -not $inDoubleQuote) {
            $inSingleQuote = -not $inSingleQuote
        }
        elseif ($character -eq '"' -and -not $inSingleQuote) {
            $inDoubleQuote = -not $inDoubleQuote
        }
        elseif ($character -eq '#' -and -not $inSingleQuote -and -not $inDoubleQuote) {
            if ($index -eq 0 -or [char]::IsWhiteSpace($Line[$index - 1])) {
                return $Line.Substring(0, $index)
            }
        }
    }
    return $Line
}

function Get-InventoryGroupHostNames {
    param(
        [Parameter(Mandatory)]
        $Inventory,

        [Parameter(Mandatory)]
        [string]$GroupName
    )

    $groupProperty = $Inventory.PSObject.Properties[$GroupName]
    if ($null -eq $groupProperty -or $null -eq $groupProperty.Value) {
        return @()
    }

    $hostsProperty = $groupProperty.Value.PSObject.Properties["hosts"]
    if ($null -eq $hostsProperty -or $null -eq $hostsProperty.Value) {
        return @()
    }

    if ($hostsProperty.Value -is [System.Management.Automation.PSCustomObject]) {
        return @($hostsProperty.Value.PSObject.Properties.Name)
    }

    return @($hostsProperty.Value)
}

function Get-InventoryHostVar {
    param(
        [Parameter(Mandatory)]
        $Hostvars,

        [Parameter(Mandatory)]
        [string]$HostName,

        [Parameter(Mandatory)]
        [string]$Name
    )

    $hostProperty = $Hostvars.PSObject.Properties[$HostName]
    if ($null -eq $hostProperty -or $null -eq $hostProperty.Value) {
        return $null
    }

    $valueProperty = $hostProperty.Value.PSObject.Properties[$Name]
    if ($null -eq $valueProperty) {
        return $null
    }

    return $valueProperty.Value
}

function Invoke-ResticInventoryChecks {
    $inventory = Join-Path $PSScriptRoot "inventory/hosts.yml"
    $inventoryJson = & ansible-inventory -i $inventory --vault-password-file $vaultPasswordScript --list | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or $null -eq $inventoryJson) {
        Write-Warning "Could not read inventory for restic consistency checks."
        return
    }

    $hostvarsProperty = $inventoryJson.PSObject.Properties["_meta"]
    if ($null -eq $hostvarsProperty -or $null -eq $hostvarsProperty.Value) {
        Write-Warning "Inventory output has no _meta.hostvars for restic consistency checks."
        return
    }

    $hostvars = $hostvarsProperty.Value.PSObject.Properties["hostvars"].Value
    $retentionKeys = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::Ordinal)
    $retentionRepoNames = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::Ordinal)
    $hasRetentionRepositories = $false
    foreach ($hostVariable in $hostvars.PSObject.Properties) {
        $retentionRepositories = Get-InventoryHostVar -Hostvars $hostvars -HostName $hostVariable.Name -Name "add_restic_retention_repositories"
        if ($null -eq $retentionRepositories -or @($retentionRepositories).Count -eq 0) {
            continue
        }

        $hasRetentionRepositories = $true
        foreach ($retentionRepository in @($retentionRepositories)) {
            $userProperty = $retentionRepository.PSObject.Properties["user"]
            $repositoryProperty = $retentionRepository.PSObject.Properties["repository"]
            $user = if ($null -ne $userProperty -and $null -ne $userProperty.Value) { [string]$userProperty.Value } else { "" }
            $repositoryName = if ($null -ne $repositoryProperty -and $null -ne $repositoryProperty.Value) { [string]$repositoryProperty.Value } else { "" }
            if (-not [string]::IsNullOrWhiteSpace($user) -and -not [string]::IsNullOrWhiteSpace($repositoryName)) {
                [void]$retentionKeys.Add("$($user.Trim())/$($repositoryName.Trim())")
            }
            if (-not [string]::IsNullOrWhiteSpace($repositoryName)) {
                [void]$retentionRepoNames.Add($repositoryName.Trim())
            }
        }
    }
    if (-not $hasRetentionRepositories) {
        Write-Warning "Inventory has no host with add_restic_retention_repositories configured; skipping repository match checks."
    }

    $resticClientHosts = @(Get-InventoryGroupHostNames -Inventory $inventoryJson -GroupName "restic_client")
    foreach ($hostName in $resticClientHosts) {
        $repositories = Get-InventoryHostVar -Hostvars $hostvars -HostName $hostName -Name "add_restic_client_repositories"
        if ($null -eq $repositories -or @($repositories).Count -eq 0) {
            Write-Warning "restic_client host '$hostName' has no add_restic_client_repositories configured."
            continue
        }

        if (-not $hasRetentionRepositories) {
            continue
        }

        foreach ($repository in @($repositories)) {
            $nameProperty = $repository.PSObject.Properties["name"]
            $urlProperty = $repository.PSObject.Properties["repository"]
            $name = if ($null -ne $nameProperty -and $null -ne $nameProperty.Value) { [string]$nameProperty.Value } else { "" }
            $url = if ($null -ne $urlProperty -and $null -ne $urlProperty.Value) { [string]$urlProperty.Value } else { "" }
            if ([string]::IsNullOrWhiteSpace($url)) {
                continue
            }

            if ($url -notmatch '^rest:(?:https?)://(?:[^/]+@)?[^/]+/(.+)$') {
                continue
            }

            $pathSegments = @($Matches[1].Trim("/") -split "/" | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
            if ($pathSegments.Count -eq 0) {
                continue
            }

            $repositoryName = $pathSegments[-1]
            $urlUser = if ($pathSegments.Count -ge 2) { $pathSegments[-2] } else { "" }
            $resolvedUser = $urlUser
            if ($resolvedUser -eq "{rest_username}") {
                $resolvedUser = ""
                $credentials = Get-InventoryHostVar -Hostvars $hostvars -HostName $hostName -Name "add_restic_client_repository_credentials"
                if ($null -ne $credentials) {
                    $credentialProperty = $credentials.PSObject.Properties[$name]
                    if ($null -ne $credentialProperty -and $null -ne $credentialProperty.Value) {
                        $restUsernameProperty = $credentialProperty.Value.PSObject.Properties["rest_username"]
                        if ($null -ne $restUsernameProperty -and $null -ne $restUsernameProperty.Value) {
                            $candidate = [string]$restUsernameProperty.Value
                            if (-not [string]::IsNullOrWhiteSpace($candidate) -and -not $candidate.StartsWith('$ANSIBLE_VAULT')) {
                                $resolvedUser = $candidate.Trim()
                            }
                        }
                    }
                }
            }

            if (-not [string]::IsNullOrWhiteSpace($resolvedUser)) {
                $expectedKey = "$resolvedUser/$repositoryName"
                if (-not $retentionKeys.Contains($expectedKey)) {
                    Write-Warning "restic_client host '$hostName' repository '$name' targets '$expectedKey' but no host in the inventory has a matching add_restic_retention_repositories entry."
                }
            }
            elseif (-not $retentionRepoNames.Contains($repositoryName)) {
                Write-Warning "restic_client host '$hostName' repository '$name' targets '$repositoryName' but no host in the inventory has a matching add_restic_retention_repositories entry."
            }
        }
    }
}

function Invoke-VpnClientDnsChecks {
    $inventory = Join-Path $PSScriptRoot "inventory/hosts.yml"
    $inventoryJson = & ansible-inventory -i $inventory --vault-password-file $vaultPasswordScript --list | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or $null -eq $inventoryJson) {
        Write-Warning "Could not read inventory for VPN client DNS checks."
        return
    }

    $hostvarsProperty = $inventoryJson.PSObject.Properties["_meta"]
    if ($null -eq $hostvarsProperty -or $null -eq $hostvarsProperty.Value) {
        Write-Warning "Inventory output has no _meta.hostvars for VPN client DNS checks."
        return
    }

    $hostvars = $hostvarsProperty.Value.PSObject.Properties["hostvars"].Value
    $foundWarning = $false
    foreach ($hostVariable in $hostvars.PSObject.Properties) {
        $hostName = $hostVariable.Name
        $hostVars = $hostVariable.Value

        $networkProperty = $hostVars.PSObject.Properties["network"]
        if ($null -eq $networkProperty -or $null -eq $networkProperty.Value) {
            continue
        }

        $lanNetworks = @()
        foreach ($suffix in $networkProperty.Value.PSObject.Properties.Name) {
            if ($suffix -eq "vpn.lan") {
                continue
            }
            if ($suffix -eq "lan" -or $suffix -like "*.lan") {
                $lanNetworks += "$suffix=$($networkProperty.Value.PSObject.Properties[$suffix].Value)"
            }
        }
        if ($lanNetworks.Count -eq 0) {
            continue
        }

        $config = Get-InventoryHostVar -Hostvars $hostvars -HostName $hostName -Name "add_vpn_client_config"
        if ([string]::IsNullOrWhiteSpace([string]$config)) {
            continue
        }

        if ([string]$config -match '(?im)^[ \t]*DNS[ \t]*=') {
            $foundWarning = $true
            Write-Warning "Host '$hostName' has a LAN address ($($lanNetworks -join ', ')) but add_vpn_client_config contains a DNS = line. Remove DNS = from the VPN client profile for LAN hosts to prevent DNS resolution issues."
        }
    }

    if (-not $foundWarning) {
        Write-Host "[ok] LAN host VPN client configs have no DNS = entries"
    }
}

function Sync-VaultTemplateComments {
    $vaultFiles = Get-ChildItem -Path $PSScriptRoot -Recurse -Filter "vault.yml" -File | Sort-Object FullName
    foreach ($vaultFile in $vaultFiles) {
        $targetFiles = @(Get-VaultTemplateTargetFiles -VaultFilePath $vaultFile.FullName)
        if ($targetFiles.Count -eq 0) {
            Write-Warning "No vault template comment target found for $(Get-RelativeRepoPath -Path $vaultFile.FullName)"
            continue
        }

        foreach ($targetFile in $targetFiles) {
            $commentLines = Get-VaultTemplateCommentLines `
                -VaultFilePath $vaultFile.FullName `
                -TargetFilePath $targetFile.FullName
            Update-VaultTemplateCommentBlock `
                -VaultFilePath $vaultFile.FullName `
                -TargetFilePath $targetFile.FullName `
                -CommentLines $commentLines
        }
    }
}

function Get-VaultTemplateTargetFiles([string]$VaultFilePath) {
    $vaultDirectory = Split-Path -Parent $VaultFilePath

    return Get-ChildItem -LiteralPath $vaultDirectory -File |
    Where-Object {
        $_.Name -ne "vault.yml" -and $_.Extension -in @(".yml", ".yaml")
    } |
    Where-Object {
        (Get-Content -LiteralPath $_.FullName -Raw) -match '(?m)^\s*# vault\.yml:\s*$'
    } |
    Sort-Object FullName
}

function Get-VaultTemplateCommentLines(
    [string]$VaultFilePath,
    [string]$TargetFilePath
) {
    $vaultContent = Get-VaultTemplateSourceContent -VaultFilePath $VaultFilePath
    $existingTemplate = Get-ExistingVaultTemplateContent -TargetFilePath $TargetFilePath
    $previousExistingTemplate = $env:HOMELAB_VAULT_TEMPLATE
    try {
        $env:HOMELAB_VAULT_TEMPLATE = $existingTemplate
        $sanitizedYaml = @($vaultContent | & $ansiblePython $vaultTemplateRendererScript) -join "`n"
        if ($LASTEXITCODE -ne 0) {
            throw "Failed to build vault template comment for $(Get-RelativeRepoPath -Path $TargetFilePath) from $(Get-RelativeRepoPath -Path $VaultFilePath)"
        }
    }
    finally {
        if ($null -eq $previousExistingTemplate) {
            Remove-Item -Path "Env:HOMELAB_VAULT_TEMPLATE" -ErrorAction SilentlyContinue
        }
        else {
            $env:HOMELAB_VAULT_TEMPLATE = $previousExistingTemplate
        }
    }

    $commentLines = [System.Collections.Generic.List[string]]::new()
    $commentLines.Add("# vault.yml:")
    if (-not [string]::IsNullOrWhiteSpace($sanitizedYaml)) {
        foreach ($line in ($sanitizedYaml -split "\r?\n")) {
            if ($line.Length -eq 0) {
                $commentLines.Add("#")
            }
            else {
                $commentLines.Add("# $line")
            }
        }
    }

    return $commentLines.ToArray()
}

function Get-ExistingVaultTemplateContent([string]$TargetFilePath) {
    $targetLines = [string[]](Get-Content -LiteralPath $TargetFilePath)
    $markerIndex = -1
    for ($lineIndex = 0; $lineIndex -lt $targetLines.Length; $lineIndex++) {
        if ($targetLines[$lineIndex].Trim() -eq "# vault.yml:") {
            $markerIndex = $lineIndex
            break
        }
    }

    if ($markerIndex -lt 0 -or $markerIndex -ge ($targetLines.Length - 1)) {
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

function Get-VaultTemplateSourceContent([string]$VaultFilePath) {
    $vaultContent = Get-Content -LiteralPath $VaultFilePath -Raw
    if (-not $vaultContent.TrimStart().StartsWith('$ANSIBLE_VAULT;')) {
        return $vaultContent
    }

    $decryptedVaultContent = & ansible-vault view $VaultFilePath --vault-password-file $vaultPasswordScript
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to decrypt $(Get-RelativeRepoPath -Path $VaultFilePath) for vault template sync"
    }

    return ($decryptedVaultContent -join "`n")
}

function Update-VaultTemplateCommentBlock(
    [string]$VaultFilePath,
    [string]$TargetFilePath,
    [string[]]$CommentLines
) {
    $originalLines = [string[]](Get-Content -LiteralPath $TargetFilePath)
    $markerIndex = -1
    for ($lineIndex = 0; $lineIndex -lt $originalLines.Length; $lineIndex++) {
        if ($originalLines[$lineIndex].Trim() -eq "# vault.yml:") {
            $markerIndex = $lineIndex
            break
        }
    }

    if ($markerIndex -lt 0) {
        Write-Warning "Skipping $(Get-RelativeRepoPath -Path $TargetFilePath): no # vault.yml: marker found"
        return
    }

    if ($markerIndex -eq 0) {
        $updatedLines = $CommentLines
    }
    else {
        $updatedLines = @($originalLines[0..($markerIndex - 1)] + $CommentLines)
    }

    $originalContent = ($originalLines -join "`n")
    $updatedContent = ($updatedLines -join "`n")
    if ($originalContent -ceq $updatedContent) {
        return
    }

    Write-Host "Syncing vault template comment in $(Get-RelativeRepoPath -Path $TargetFilePath) from $(Get-RelativeRepoPath -Path $VaultFilePath)"
    Set-Content -LiteralPath $TargetFilePath -Encoding utf8NoBOM -Value $updatedLines
}

function Assert-DevContainerRuntime {
    if ([string]::IsNullOrWhiteSpace($ansiblePython)) {
        throw "ANSIBLE_PYTHON is not set. Run this script inside the dev container."
    }
    if (-not (Test-Path -LiteralPath $ansiblePython)) {
        throw "ANSIBLE_PYTHON does not exist: $ansiblePython. Run this script inside the dev container."
    }
    if (-not (Get-Command ansible-lint -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: 'ansible-lint' not found on PATH. Run this script inside the dev container."
    }
    if (-not (Get-Command ansible-playbook -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: 'ansible-playbook' not found on PATH. Run this script inside the dev container."
    }
    if (-not (Get-Command ansible-vault -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: 'ansible-vault' not found on PATH. Run this script inside the dev container."
    }
}


Main
