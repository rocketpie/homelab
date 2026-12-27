#!/usr/bin/env pwsh
#Requires -Version 7

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$runScript = Join-Path $repoRoot "run.ps1"
$readInventoryScript = Join-Path $repoRoot "tools/Read-Inventory.ps1"
$workRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("run-target-selection-" + [guid]::NewGuid().ToString("N"))
$fakeBin = Join-Path $workRoot "bin"
$homeDir = Join-Path $workRoot "home"
$activeDir = Join-Path $homeDir ".homelab-active"
$socketPath = Join-Path $workRoot "agent.sock"
$vaultPasswordPath = Join-Path $workRoot "vault_pass"
$logPath = Join-Path $workRoot "ansible.log"
$stdoutPath = Join-Path $workRoot "list-hosts.stdout"
$stderrPath = Join-Path $workRoot "list-hosts.stderr"

$originalPath = $env:PATH
$originalHome = $env:HOME
$originalLog = $env:FAKE_ANSIBLE_LOG
$originalStdout = $env:FAKE_ANSIBLE_STDOUT
$originalStderr = $env:FAKE_ANSIBLE_STDERR
$originalExit = $env:FAKE_ANSIBLE_EXIT
$originalRunExit = $env:FAKE_ANSIBLE_RUN_EXIT

function Write-UnixText([string]$Path, [string]$Content) {
    $normalized = $Content -replace "`r`n", "`n"
    [System.IO.File]::WriteAllText($Path, $normalized)
}

function Assert-True([bool]$Condition, [string]$Message) {
    if (-not $Condition) {
        throw $Message
    }
}

function Set-FakeListHosts {
    param(
        [string]$Stdout,
        [string]$Stderr = "",
        [int]$ExitCode = 0
    )

    Remove-Item -LiteralPath $logPath -Force -ErrorAction SilentlyContinue
    Write-UnixText $stdoutPath $Stdout
    Write-UnixText $stderrPath $Stderr
    $env:FAKE_ANSIBLE_LOG = $logPath
    $env:FAKE_ANSIBLE_STDOUT = $stdoutPath
    $env:FAKE_ANSIBLE_STDERR = $stderrPath
    $env:FAKE_ANSIBLE_EXIT = [string]$ExitCode
    $env:FAKE_ANSIBLE_RUN_EXIT = "0"
}

function Invoke-RunScript([string[]]$Arguments) {
    $output = & pwsh -NoProfile $runScript @Arguments 2>&1 | Out-String
    $normalized = $output -replace "`e\[[0-9;?]*[ -/]*[@-~]", ""
    $normalized = [regex]::Replace($normalized, '(?m)^\s*\|\s?', '')
    $normalized = $normalized -replace '\s+', ' '
    return [pscustomobject]@{
        Output   = $normalized
        ExitCode = $LASTEXITCODE
    }
}

function Get-Invocations {
    if (-not (Test-Path -LiteralPath $logPath)) {
        return @()
    }
    return @(Get-Content -LiteralPath $logPath | Where-Object { $_ -like "INVOKE*" })
}

$multiHostOutput = @'
playbook: playbooks/add-public-gateway.yml

  play #1 (vpn_gateway:website): Configure public gateway	TAGS: []
    pattern: ['vpn_gateway:website']
    hosts (2):
      gateway1
      gateway-agent
'@

$duplicateHostOutput = @'
playbook: playbooks/add-docker.yml

  play #1 (docker): Configure Docker hosts	TAGS: []
    pattern: ['docker']
    hosts (1):
      dockerhost2

  play #2 (paperless): Configure Paperless	TAGS: []
    pattern: ['paperless']
    hosts (1):
      dockerhost2

  play #3 (immich): Configure Immich	TAGS: []
    pattern: ['immich']
    hosts (1):
      dockerhost2
'@

$emptyHostOutput = @'
playbook: playbooks/empty.yml

  play #1 (empty): Empty group	TAGS: []
    pattern: ['empty']
    hosts (0):
'@

try {
    New-Item -ItemType Directory -Path $fakeBin, $activeDir -Force | Out-Null
    Write-UnixText $socketPath ""
    Write-UnixText $vaultPasswordPath "test-vault-password"

    $state = [ordered]@{
        environment           = "Test"
        generation            = "test"
        updatedAt             = (Get-Date).ToUniversalTime().ToString("o")
        vaultPasswordFile     = $vaultPasswordPath
        hostVaultPasswordFile = $vaultPasswordPath
        sshAgentSocket        = $socketPath
        hostSshAgentSocket    = $socketPath
        sshPublicKey          = "ssh-ed25519 AAAAC3Nza test@example"
        managedVaults         = @()
    }
    Write-UnixText (Join-Path $activeDir "homelab-environment.json") ($state | ConvertTo-Json -Depth 5)

    Write-UnixText (Join-Path $fakeBin "ansible-playbook") @'
#!/bin/bash
{
  printf 'INVOKE'
  printf ' [%s]' "$@"
  printf '\n'
} >> "$FAKE_ANSIBLE_LOG"
if [[ " $* " == *" --list-hosts "* ]]; then
  if [[ -n "$FAKE_ANSIBLE_STDOUT" && -f "$FAKE_ANSIBLE_STDOUT" ]]; then /bin/cat "$FAKE_ANSIBLE_STDOUT"; fi
  if [[ -n "$FAKE_ANSIBLE_STDERR" && -f "$FAKE_ANSIBLE_STDERR" ]]; then /bin/cat "$FAKE_ANSIBLE_STDERR" >&2; fi
  exit "${FAKE_ANSIBLE_EXIT:-0}"
fi
exit "${FAKE_ANSIBLE_RUN_EXIT:-0}"
'@
    Write-UnixText (Join-Path $fakeBin "ssh-add") @'
#!/bin/bash
exit 0
'@
    & chmod +x (Join-Path $fakeBin "ansible-playbook") (Join-Path $fakeBin "ssh-add")
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to make fake commands executable."
    }

    $env:PATH = "$fakeBin$([System.IO.Path]::PathSeparator)$originalPath"
    $env:HOME = $homeDir

    # Multi-host playbook: fail closed with sorted hosts and raw --list-hosts output.
    Set-FakeListHosts -Stdout $multiHostOutput -Stderr "[WARNING]: test warning`n"
    $result = Invoke-RunScript @("add-public-gateway.yml")
    Assert-True ($result.ExitCode -ne 0) "Multi-host playbook should fail without -Limit."
    Assert-True ($result.Output -match "targets 2 hosts") "Multi-host failure should state the host count."
    Assert-True ($result.Output -match "gateway-agent") "Multi-host failure should list sorted hosts."
    Assert-True ($result.Output -match "gateway1") "Multi-host failure should include all discovered hosts."
    Assert-True ($result.Output -match "hosts \(2\):") "Multi-host failure should include --list-hosts output."
    Assert-True ($result.Output -match "-Limit all") "Multi-host failure should suggest -Limit all."
    $invocations = @(Get-Invocations)
    Assert-True ($invocations.Count -eq 1) "Multi-host failure should not execute the playbook."
    Assert-True ($invocations[0] -match "\[--list-hosts\]") "Multi-host discovery should pass --list-hosts."

    # Single host repeated across plays: de-duplicate and run normally despite stderr warnings.
    Set-FakeListHosts -Stdout $duplicateHostOutput -Stderr "[WARNING]: warning on stderr only`n"
    $result = Invoke-RunScript @("add-docker.yml")
    Assert-True ($result.ExitCode -eq 0) "Single-host deduplicated playbook should run.`n$($result.Output)"
    $invocations = @(Get-Invocations)
    Assert-True ($invocations.Count -eq 2) "Single-host playbook should discover once and then run once."
    Assert-True ($invocations[0] -match "\[--list-hosts\]") "First invocation should discover hosts."
    Assert-True ($invocations[1] -notmatch "\[--list-hosts\]") "Second invocation should be the real run."

    # Zero hosts: fail closed instead of silently running a no-op playbook.
    Set-FakeListHosts -Stdout $emptyHostOutput
    $result = Invoke-RunScript @("add-autoupdate.yml")
    Assert-True ($result.ExitCode -ne 0) "Zero-host playbook should fail without -Limit."
    Assert-True ($result.Output -match "matched no hosts") "Zero-host failure should explain the problem."
    Assert-True ($result.Output -match "hosts \(0\):") "Zero-host failure should include --list-hosts output."
    $invocations = @(Get-Invocations)
    Assert-True ($invocations.Count -eq 1) "Zero-host failure should not execute the playbook."

    # --list-hosts failure: surface the error, do not treat it as zero hosts.
    Set-FakeListHosts -Stdout "" -Stderr "[ERROR]: Specified inventory, host pattern and/or --limit leaves us with no hosts to target.`n" -ExitCode 1
    $result = Invoke-RunScript @("add-public-gateway.yml")
    Assert-True ($result.ExitCode -ne 0) "Discovery error should fail."
    Assert-True ($result.Output -match "Target discovery failed") "Discovery error should name the failed step."
    Assert-True ($result.Output -match "leaves us with no hosts to target") "Discovery error should include stderr.`n$($result.Output)"
    Assert-True ($result.Output -notmatch "matched no hosts") "Discovery error should not be reported as zero hosts."
    $invocations = @(Get-Invocations)
    Assert-True ($invocations.Count -eq 1) "Discovery error should not execute the playbook."

    # -Limit short-circuits discovery and is passed straight through.
    Set-FakeListHosts -Stdout $multiHostOutput
    $result = Invoke-RunScript @("add-public-gateway.yml", "-Limit", "gateway1")
    Assert-True ($result.ExitCode -eq 0) "Explicit -Limit should bypass discovery and run.`n$($result.Output)"
    $invocations = @(Get-Invocations)
    Assert-True ($invocations.Count -eq 1) "-Limit should trigger exactly one ansible-playbook invocation."
    Assert-True ($invocations[0] -notmatch "\[--list-hosts\]") "-Limit should skip discovery."
    Assert-True ($invocations[0] -match "\[--limit\] \[gateway1\]") "-Limit should be passed as --limit gateway1."

    # Inventory helper and -Limit completion.
    $inventoryHosts = @(& $readInventoryScript)
    Assert-True ($inventoryHosts.Count -gt 0) "Read-Inventory.ps1 should return hosts."
    Assert-True ($inventoryHosts -contains "gateway1") "Inventory hosts should include gateway1."
    Assert-True (($inventoryHosts -join "`n") -eq (($inventoryHosts | Sort-Object) -join "`n")) "Inventory hosts should be sorted."
    Assert-True (($inventoryHosts | Select-Object -Unique).Count -eq $inventoryHosts.Count) "Inventory hosts should be unique."

    Push-Location $repoRoot
    try {
        $line = "./run.ps1 add-public-gateway.yml -Limit gat"
        $completion = TabExpansion2 $line $line.Length
        $texts = @($completion.CompletionMatches | ForEach-Object { $_.CompletionText })
        Assert-True ($texts -contains "gateway1") "-Limit completion should include gateway1."
        Assert-True ($texts -contains "gateway-agent") "-Limit completion should include gateway-agent."

        $line = "./run.ps1 add-public-gateway.yml -Limit gateway1,gate"
        $completion = TabExpansion2 $line $line.Length
        $prefix = $line.Substring(0, $completion.ReplacementIndex)
        $suffix = $line.Substring($completion.ReplacementIndex + $completion.ReplacementLength)
        $candidates = @($completion.CompletionMatches | ForEach-Object { $prefix + $_.CompletionText + $suffix })
        Assert-True (@($candidates | Where-Object { $_ -like "*-Limit gateway1,gateway-agent" }).Count -eq 1) "Comma-separated -Limit completion should preserve the existing prefix."
    }
    finally {
        Pop-Location
    }

    Write-Host "verify-run-target-selection.ps1 passed"
}
finally {
    $env:PATH = $originalPath
    $env:HOME = $originalHome
    if ($null -eq $originalLog) { Remove-Item Env:FAKE_ANSIBLE_LOG -ErrorAction SilentlyContinue } else { $env:FAKE_ANSIBLE_LOG = $originalLog }
    if ($null -eq $originalStdout) { Remove-Item Env:FAKE_ANSIBLE_STDOUT -ErrorAction SilentlyContinue } else { $env:FAKE_ANSIBLE_STDOUT = $originalStdout }
    if ($null -eq $originalStderr) { Remove-Item Env:FAKE_ANSIBLE_STDERR -ErrorAction SilentlyContinue } else { $env:FAKE_ANSIBLE_STDERR = $originalStderr }
    if ($null -eq $originalExit) { Remove-Item Env:FAKE_ANSIBLE_EXIT -ErrorAction SilentlyContinue } else { $env:FAKE_ANSIBLE_EXIT = $originalExit }
    if ($null -eq $originalRunExit) { Remove-Item Env:FAKE_ANSIBLE_RUN_EXIT -ErrorAction SilentlyContinue } else { $env:FAKE_ANSIBLE_RUN_EXIT = $originalRunExit }
    Remove-Item -LiteralPath $workRoot -Recurse -Force -ErrorAction SilentlyContinue
}
