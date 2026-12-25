#!/usr/bin/env pwsh
#Requires -Version 7

[CmdletBinding(DefaultParameterSetName = "Help")]
param(
    [Parameter(ParameterSetName = "Connect", Position = 0, Mandatory = $true)]
    [Parameter(ParameterSetName = "ResetTrust", Position = 0, Mandatory = $true)]
    [ArgumentCompleter({
            param($commandName, $parameterName, $wordToComplete, $commandAst, $fakeBoundParameters)

            $inventory = $null
            if (-not [string]::IsNullOrWhiteSpace($PSScriptRoot)) {
                $inventory = Join-Path $PSScriptRoot "inventory/hosts.yml"
            }
            if ([string]::IsNullOrWhiteSpace($inventory) -or -not (Test-Path -LiteralPath $inventory)) {
                $directory = (Get-Location).Path
                while (-not [string]::IsNullOrWhiteSpace($directory)) {
                    $candidate = Join-Path $directory "inventory/hosts.yml"
                    if (Test-Path -LiteralPath $candidate) {
                        $inventory = $candidate
                        break
                    }
                    $parent = Split-Path -Path $directory -Parent
                    if ([string]::IsNullOrWhiteSpace($parent) -or $parent -eq $directory) {
                        break
                    }
                    $directory = $parent
                }
            }
            if ([string]::IsNullOrWhiteSpace($inventory) -or -not (Test-Path -LiteralPath $inventory)) {
                return
            }

            $seen = [System.Collections.Generic.HashSet[string]]::new()
            $hostEntryIndent = -1
            foreach ($line in Get-Content -LiteralPath $inventory) {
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
                    $name = $Matches[1]
                    if ($name -like "$wordToComplete*" -and $seen.Add($name)) {
                        [System.Management.Automation.CompletionResult]::new($name, $name, 'ParameterValue', $name)
                    }
                    continue
                }
                if ($trimmed.Length -gt 0 -and $indent -lt $hostEntryIndent) {
                    $hostEntryIndent = -1
                }
            }
        })]
    [string]$HostName,

    [Parameter(ParameterSetName = "ResetTrust", Mandatory = $true)]
    [switch]$ResetTrust,

    [Parameter(ParameterSetName = "Help")]
    [switch]$Help,

    [Parameter(ParameterSetName = "Connect", ValueFromRemainingArguments = $true)]
    [string[]]$SshArguments
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

Set-Variable -Scope Script -Name 'repoRoot' -Value $PSScriptRoot
Set-Variable -Scope Script -Name 'activeEnvironmentStatePath' -Value (Join-Path $HOME ".homelab-active/homelab-environment.json")

function Write-Help {
    Write-Host "Usage:"
    Write-Host "  ./ssh-connect.ps1 <host> [ssh arguments...]"
    Write-Host "  ./ssh-connect.ps1 <host> -ResetTrust"
    Write-Host "  ./ssh-connect.ps1 -Help"
    Write-Host ""
    Write-Host "Connects to an inventory host using the active environment's SSH agent."
    Write-Host "The user and address come from the host's inventory ansible_user and ansible_host."
    Write-Host ""
    Write-Host "Arguments:"
    Write-Host "  <host>             Inventory host name, e.g. gateway1 (tab-completion lists them)"
    Write-Host "  [ssh arguments]    Passed to ssh unchanged, e.g. a remote command or -A"
    Write-Host ""
    Write-Host "Options:"
    Write-Host "  -ResetTrust        Reset the stored SSH host key for the inventory host and exit"
    Write-Host ""
    Write-Host "Reset the stored key with './ssh-connect.ps1 <host> -ResetTrust' (no active environment needed)."
    Write-Host "Activate an environment on the container host first:"
    Write-Host "  pwsh Set-Environment.ps1 -Environment <name>"
}

function Main {
    switch ($PSCmdlet.ParameterSetName) {
        "Connect" {
            Invoke-Ssh -Name $HostName -Arguments $SshArguments
        }
        "ResetTrust" {
            Reset-SshTrust -Name $HostName -Address (Get-InventoryHostAddress $HostName)
        }
        default {
            Write-Help
        }
    }
}

function Get-ActiveEnvironmentState {
    if (-not (Test-Path -LiteralPath $activeEnvironmentStatePath)) {
        return $null
    }

    $raw = Get-Content -LiteralPath $activeEnvironmentStatePath -Raw
    if ([string]::IsNullOrWhiteSpace($raw)) {
        return $null
    }
    return $raw | ConvertFrom-Json
}

function Resolve-HomePath([string]$Path) {
    if ([string]::IsNullOrWhiteSpace($Path)) {
        return $null
    }
    if ($Path.StartsWith("~")) {
        return Join-Path $HOME $Path.Substring(1).TrimStart("/", "\")
    }
    return $Path
}

function Get-ActiveRuntimePath($State, [string]$ContainerProperty, [string]$HostProperty) {
    $containerPath = Resolve-HomePath $State.$ContainerProperty
    if (-not [string]::IsNullOrWhiteSpace($containerPath) -and (Test-Path -LiteralPath $containerPath)) {
        return $containerPath
    }

    $hostPath = $State.$HostProperty
    if (-not [string]::IsNullOrWhiteSpace($hostPath) -and (Test-Path -LiteralPath $hostPath)) {
        return $hostPath
    }

    return $containerPath
}

function Use-ActiveEnvironment($State) {
    $socketPath = Get-ActiveRuntimePath $State "sshAgentSocket" "hostSshAgentSocket"
    if ([string]::IsNullOrWhiteSpace($socketPath) -or -not (Test-Path -LiteralPath $socketPath)) {
        throw "Active environment '$($State.environment)' SSH agent socket not found. Run Set-Environment.ps1 on the container host."
    }

    $env:SSH_AUTH_SOCK = $socketPath
    Remove-Item Env:SSH_AGENT_PID -ErrorAction SilentlyContinue

    if (Get-Command "ssh-add" -ErrorAction SilentlyContinue) {
        & ssh-add -l 2>$null | Out-Null
        if ($LASTEXITCODE -ne 0) {
            throw "Active environment '$($State.environment)' SSH agent has no key loaded. Run Set-Environment.ps1 on the container host."
        }
    }
}

function Get-InventoryHostNames {
    $inventory = Join-Path $repoRoot "inventory/hosts.yml"
    if (-not (Test-Path -LiteralPath $inventory)) {
        throw "Inventory not found: $inventory"
    }

    $names = [System.Collections.Generic.List[string]]::new()
    $seen = [System.Collections.Generic.HashSet[string]]::new()
    $hostEntryIndent = -1
    foreach ($line in Get-Content -LiteralPath $inventory) {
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
            if ($seen.Add($Matches[1])) {
                $names.Add($Matches[1])
            }
            continue
        }
        if ($trimmed.Length -gt 0 -and $indent -lt $hostEntryIndent) {
            $hostEntryIndent = -1
        }
    }

    return $names.ToArray()
}

function Get-InventoryHostAddress([string]$Name) {
    $lines = @(Get-Content -LiteralPath (Join-Path $repoRoot "inventory/hosts.yml"))
    for ($i = 0; $i -lt $lines.Count; $i++) {
        if ($lines[$i] -notmatch ('^(\s+)' + [regex]::Escape($Name) + ':\s*$')) {
            continue
        }
        $indent = $Matches[1].Length
        for ($j = $i + 1; $j -lt $lines.Count; $j++) {
            $trimmed = $lines[$j].Trim()
            if ($trimmed.Length -gt 0 -and ($lines[$j].Length - $lines[$j].TrimStart().Length) -le $indent) {
                break
            }
            if ($trimmed -match '^ansible_host:\s*(.+?)\s*$') {
                return $Matches[1].Trim('"', "'")
            }
        }
        break
    }
    return $Name
}

function Get-InventoryHostInfo([string]$Name, [string]$VaultPasswordFile) {
    Require-Command "ansible-inventory"

    $inventory = Join-Path $repoRoot "inventory/hosts.yml"
    if (-not (Test-Path -LiteralPath $inventory)) {
        throw "Inventory not found: $inventory"
    }

    $knownHosts = Get-InventoryHostNames
    if ($Name -notin $knownHosts) {
        throw "Unknown inventory host: $Name. Available hosts: $($knownHosts -join ', ')"
    }

    $arguments = @("-i", $inventory, "--host", $Name)
    if (-not [string]::IsNullOrWhiteSpace($VaultPasswordFile)) {
        $arguments += @("--vault-password-file", $VaultPasswordFile)
    }

    $output = & ansible-inventory @arguments
    if ($LASTEXITCODE -ne 0) {
        throw "Could not read inventory host '$Name'. Check the inventory and the active environment's vault password."
    }

    $json = ($output -join "`n").Trim()
    if ([string]::IsNullOrWhiteSpace($json) -or $json -eq "{}") {
        throw "Unknown inventory host: $Name"
    }

    return $json | ConvertFrom-Json
}

function Get-ObjectProperty($Object, [string]$Name) {
    if ($null -eq $Object) {
        return $null
    }
    $property = $Object.PSObject.Properties[$Name]
    if ($null -eq $property) {
        return $null
    }
    return $property.Value
}

function Reset-SshTrust([string]$Name, [string]$Address) {
    Require-Command "ssh-keygen"
    Require-Command "ssh-keyscan"

    $knownHosts = Join-Path $HOME ".ssh/known_hosts"
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $knownHosts) | Out-Null
    if (-not (Test-Path -LiteralPath $knownHosts)) {
        New-Item -ItemType File -Path $knownHosts | Out-Null
    }

    Write-Host "Resetting SSH host key for $Name ($Address)"
    & ssh-keygen -R $Address -f $knownHosts | Out-Host
    $keys = @(& ssh-keyscan -H -T 5 $Address)
    if ($LASTEXITCODE -ne 0 -or $keys.Count -eq 0) {
        throw "ssh-keyscan failed for $Address"
    }
    $keys | Add-Content -LiteralPath $knownHosts
    & chmod 600 $knownHosts
    Write-Host "Added SSH host key for $Address"
}

function Invoke-SshClient([string[]]$Arguments) {
    $startInfo = [System.Diagnostics.ProcessStartInfo]::new("ssh")
    $startInfo.UseShellExecute = $false
    $startInfo.RedirectStandardError = $true
    foreach ($argument in $Arguments) {
        $startInfo.ArgumentList.Add($argument)
    }

    $process = [System.Diagnostics.Process]::Start($startInfo)
    $stderrLines = [System.Collections.Generic.List[string]]::new()
    while ($null -ne ($line = $process.StandardError.ReadLine())) {
        $stderrLines.Add($line)
        [Console]::Error.WriteLine($line)
    }
    $process.WaitForExit()

    return [pscustomobject]@{
        ExitCode      = $process.ExitCode
        StandardError = ($stderrLines -join "`n")
    }
}

function Invoke-Ssh([string]$Name, [string[]]$Arguments) {
    Require-Command "ssh"

    $activeEnvironment = Get-ActiveEnvironmentState
    if ($null -eq $activeEnvironment) {
        throw "No active environment. Run 'pwsh Set-Environment.ps1' on the container host."
    }
    Use-ActiveEnvironment $activeEnvironment

    $vaultPasswordFile = Get-ActiveRuntimePath $activeEnvironment "vaultPasswordFile" "hostVaultPasswordFile"
    if (-not [string]::IsNullOrWhiteSpace($vaultPasswordFile) -and -not (Test-Path -LiteralPath $vaultPasswordFile)) {
        throw "Active environment vault password file not found. Run Set-Environment.ps1 on the container host."
    }

    $hostInfo = Get-InventoryHostInfo -Name $Name -VaultPasswordFile $vaultPasswordFile

    $user = Get-ObjectProperty $hostInfo "ansible_user"
    if ([string]::IsNullOrWhiteSpace($user)) {
        throw "Inventory host '$Name' has no ansible_user. Define it in inventory/hosts.yml or host_vars."
    }

    $address = Get-ObjectProperty $hostInfo "ansible_host"
    if ([string]::IsNullOrWhiteSpace($address)) {
        $address = $Name
    }

    $sshArguments = @()
    $port = Get-ObjectProperty $hostInfo "ansible_port"
    if (-not [string]::IsNullOrWhiteSpace([string]$port)) {
        $sshArguments += @("-p", [string]$port)
    }
    $sshArguments += "$user@$address"
    if ($null -ne $Arguments -and $Arguments.Count -gt 0) {
        $sshArguments += $Arguments
    }

    Write-Host "Connecting to $Name as $user@$address"
    $result = Invoke-SshClient -Arguments $sshArguments
    if ($result.ExitCode -ne 0) {
        if ($result.StandardError -match 'Host key verification failed|REMOTE HOST IDENTIFICATION HAS CHANGED') {
            Write-Host ""
            Write-Host "SSH host key verification failed for '$Name'."
            Write-Host "Reset the stored key with: ./ssh-connect.ps1 $Name -ResetTrust"
            Write-Host "Then reconnect with: ./ssh-connect.ps1 $Name"
        }
        exit $result.ExitCode
    }
}

function Require-Command([string]$Name) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: '$Name' not found on PATH."
    }
}

Main
