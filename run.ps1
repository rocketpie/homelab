#!/usr/bin/env pwsh
#Requires -Version 7

[CmdletBinding(DefaultParameterSetName = "Help")]
param(
    [Parameter(ParameterSetName = "Help")]
    [switch]$Help,

    [Parameter(ParameterSetName = "Run", Position = 1)]
    [ArgumentCompleter({
            param($commandName, $parameterName, $wordToComplete, $commandAst, $fakeBoundParameters)

            $playbooksPath = Join-Path $PSScriptRoot "playbooks"
            if (-not (Test-Path $playbooksPath)) { return }

            Get-ChildItem -Path $playbooksPath -File -ErrorAction SilentlyContinue |
            Where-Object { $_.Extension -in ".yml", ".yaml" } |
            ForEach-Object { $_.Name } |
            Where-Object { $_ -like "$wordToComplete*" } |
            Sort-Object
        })]
    [string]$Playbook,

    [Parameter(ParameterSetName = "Run")]
    [ArgumentCompleter({
            param($commandName, $parameterName, $wordToComplete, $commandAst, $fakeBoundParameters)

            $inventoryHelper = Join-Path $PSScriptRoot "tools/Read-Inventory.ps1"
            if (-not (Test-Path -LiteralPath $inventoryHelper)) { return }
            $hosts = @(& $inventoryHelper)

            $prefix = ""
            $current = $wordToComplete
            if ($current -match '^(.*,)(.*)$') {
                $prefix = $Matches[1]
                $current = $Matches[2]
            }

            foreach ($hostName in $hosts) {
                if ($hostName -like "$current*") {
                    $completion = "$prefix$hostName"
                    [System.Management.Automation.CompletionResult]::new($completion, $hostName, 'ParameterValue', $hostName)
                }
            }
        })]
    [string[]]$Limit,

    [Parameter(ParameterSetName = "Run")]
    [string[]]$Tags
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

Set-Variable -Scope Script -Name 'activeEnvironmentStatePath' -Value (Join-Path $HOME ".homelab-active/homelab-environment.json")

$debugEnabled = $PSBoundParameters.ContainsKey('Debug')

function Write-Help {
    Write-Host "Usage:"
    Write-Host "  pwsh run.ps1 <playbook> [-Limit <host>[,<host>]] [-Tags <tag>[,<tag>]] [-Debug]"
    Write-Host "  pwsh run.ps1 -Help"
    Write-Host ""
    Write-Host "Arguments:"
    Write-Host "  <playbook>             Playbook file from playbooks/, e.g. add-vm.yml (tab-completion lists them)"
    Write-Host ""
    Write-Host "Options:"
    Write-Host "  -Help                  Show this help (default)"
    Write-Host "  -Limit                 Pass or require an Ansible host limit, e.g. -Limit gateway1"
    Write-Host "  -Tags                  Pass Ansible task tags, e.g. -Tags restic_users"
    Write-Host "  -Debug                 Run ansible-playbook with -v"
    Write-Host ""
    Write-Host "This is a convenience wrapper around ansible-playbook. For the current pwsh session it:"
    Write-Host "  - tab-completes playbook names and -Limit inventory hosts"
    Write-Host "  - requires an active environment published by Set-Environment.ps1"
    Write-Host "  - uses the host ssh-agent socket and the tmpfs vault password."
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

        "Run" {
            Invoke-Playbook -PlaybookName $Playbook -Limit $Limit -Tags $Tags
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

    # TODO: this is part of the legacy runtime, which is not supported anymore. 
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

function ConvertFrom-AnsibleListHostsOutput([string]$Output) {
    $seen = [System.Collections.Generic.HashSet[string]]::new()
    $inHosts = $false
    $hostsIndent = -1

    foreach ($line in ($Output -split "\r?\n")) {
        if ($line -match '^(\s*)hosts \(\d+\):\s*$') {
            $hostsIndent = $Matches[1].Length
            $inHosts = $true
            continue
        }
        if (-not $inHosts) {
            continue
        }

        if ([string]::IsNullOrWhiteSpace($line)) {
            continue
        }

        $indent = $line.Length - $line.TrimStart().Length
        if ($indent -le $hostsIndent) {
            $inHosts = $false
            continue
        }

        [void]$seen.Add($line.Trim())
    }

    return @($seen | Sort-Object)
}

function Invoke-CapturedProcess([string]$FilePath, [string[]]$Arguments) {
    $startInfo = [System.Diagnostics.ProcessStartInfo]::new()
    $startInfo.FileName = $FilePath
    $startInfo.UseShellExecute = $false
    $startInfo.RedirectStandardOutput = $true
    $startInfo.RedirectStandardError = $true
    foreach ($argument in $Arguments) {
        $startInfo.ArgumentList.Add($argument)
    }

    $process = [System.Diagnostics.Process]::new()
    try {
        $process.StartInfo = $startInfo
        [void]$process.Start()
        $stdoutTask = $process.StandardOutput.ReadToEndAsync()
        $stderrTask = $process.StandardError.ReadToEndAsync()
        $process.WaitForExit()
        return [pscustomobject]@{
            ExitCode       = $process.ExitCode
            StandardOutput = $stdoutTask.GetAwaiter().GetResult()
            StandardError  = $stderrTask.GetAwaiter().GetResult()
        }
    }
    finally {
        $process.Dispose()
    }
}

function Format-ListHostsResult($Result) {
    $sections = @()
    if (-not [string]::IsNullOrWhiteSpace($Result.StandardOutput)) {
        $sections += "stdout:`n$($Result.StandardOutput.TrimEnd())"
    }
    if (-not [string]::IsNullOrWhiteSpace($Result.StandardError)) {
        $sections += "stderr:`n$($Result.StandardError.TrimEnd())"
    }
    return ($sections -join "`n")
}

function Invoke-Playbook([string]$PlaybookName, [string[]]$Limit, [string[]]$Tags) {
    Require-Command "ansible-playbook"

    $activeEnvironment = Get-ActiveEnvironmentState
    if ($null -eq $activeEnvironment) {
        throw "No active environment. Run Set-Environment.ps1 on the container host."
    }
    Use-ActiveEnvironment $activeEnvironment

    $inventory = Join-Path $PSScriptRoot "inventory/hosts.yml"
    if (-not (Test-Path $inventory)) {
        throw "Inventory not found: $inventory"
    }

    $playbookPath = Join-Path $PSScriptRoot ("playbooks/{0}" -f $PlaybookName)
    if (-not (Test-Path $playbookPath)) {
        throw "Playbook not found: $playbookPath"
    }

    $ansibleArgs = @("-i", $inventory, $playbookPath)
    $activeVaultPasswordFile = Get-ActiveRuntimePath $activeEnvironment "vaultPasswordFile" "hostVaultPasswordFile"
    if (-not [string]::IsNullOrWhiteSpace($activeVaultPasswordFile)) {
        if (-not (Test-Path -LiteralPath $activeVaultPasswordFile)) {
            throw "Active environment vault password file not found. Run Set-Environment.ps1 on the container host."
        }
        $ansibleArgs += @("--vault-password-file", $activeVaultPasswordFile)
    }

    # The active environment is the only key source. 
    # Ansible uses the active agent and public key instead. 
    # Pass the values as JSON so the spaces in a public key survive Ansible's extra-vars parser.
    $extraVars = [ordered]@{    }
    if (-not [string]::IsNullOrWhiteSpace($activeEnvironment.sshPublicKey)) {
        $extraVars['ansible_admin_ssh_public_key'] = $activeEnvironment.sshPublicKey
    }
    $ansibleArgs += @("--extra-vars", ($extraVars | ConvertTo-Json -Compress))

    $hasLimit = $null -ne $Limit -and $Limit.Count -gt 0
    if ($hasLimit) {
        $ansibleArgs += @("--limit", ($Limit -join ","))
    }
    else {
        $discoveryResult = Invoke-CapturedProcess -FilePath "ansible-playbook" -Arguments (@($ansibleArgs) + "--list-hosts")
        $listHostsOutput = Format-ListHostsResult $discoveryResult

        if ($discoveryResult.ExitCode -ne 0) {
            throw "Target discovery failed for '$PlaybookName' (ansible-playbook --list-hosts exited $($discoveryResult.ExitCode)).`n$listHostsOutput"
        }

        $discoveredHosts = @(ConvertFrom-AnsibleListHostsOutput -Output $discoveryResult.StandardOutput)
        if ($discoveredHosts.Count -eq 0) {
            throw "Playbook '$PlaybookName' matched no hosts; refusing to run.`n$listHostsOutput"
        }
        if ($discoveredHosts.Count -gt 1) {
            $hostLines = ($discoveredHosts | ForEach-Object { "  $_" }) -join "`n"
            throw @"
Playbook '$PlaybookName' targets $($discoveredHosts.Count) hosts:
$hostLines

Pass -Limit <host[,host]> or -Limit all to choose targets, then rerun.

--list-hosts output:
$listHostsOutput
"@
        }
    }

    if ($null -ne $Tags -and $Tags.Count -gt 0) {
        $ansibleArgs += @("--tags", ($Tags -join ","))
    }

    if ($debugEnabled) {
        Write-Host "Debug enabled: forwarding -v to ansible-playbook"
        $ansibleArgs += "-v"
    }

    Write-Host "Running: $playbookPath (inventory: $inventory)"
    & ansible-playbook @ansibleArgs
}

function Require-Command([string]$Name) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: '$Name' not found on PATH. Run this script inside the dev container."
    }
}

Main
