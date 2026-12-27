#!/usr/bin/env pwsh
#Requires -Version 7

# Goals:
# - Render the website deploy script and validator with the same
#   Ansible templating used on the gateway.
# - Exercise the manifest validator against policy: reserved domain, allowed
#   suffix, schema, and runtime limits.
# - Check the deploy script parses and keeps the host-owned safety steps.

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$script:repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$script:roleRoot = Join-Path $script:repoRoot "playbooks/roles/add_website"
$script:defaultsPath = Join-Path $script:roleRoot "defaults/main.yml"
$script:deployTemplate = Join-Path $script:roleRoot "templates/website-deploy.sh.j2"
$script:validatorTemplate = Join-Path $script:roleRoot "templates/website-validate.py.j2"
$script:schemaPath = Join-Path $script:roleRoot "templates/website-schema.json"
$script:deployTestContext = $null

function Main {
    try {
        Test-RequiredCommands-Available
        Test-DeployScript-RendersAndParses
        Test-ManifestValidator-AcceptsValidManifest
        Test-ManifestValidator-RejectsReservedDomain
        Test-ManifestValidator-RejectsDisallowedDomain
        Test-ManifestValidator-RejectsUnknownField
        Test-ManifestValidator-RejectsOverLimitMemory
        Test-ManifestValidator-RejectsNameMismatch

        Write-Host "website deploy verification passed"
    }
    finally {
        Remove-DeployTestContext
    }
}

function Test-RequiredCommands-Available {
    foreach ($command in @("ansible-playbook", "bash", "python3")) {
        Assert-Command $command
    }
}

function Test-DeployScript-RendersAndParses {
    $context = Get-DeployTestContext

    $rendered = Get-Content -LiteralPath $context.DeployPath -Raw
    foreach ($required in @(
            "docker compose",
            "caddy validate",
            "caddy reload",
            "setfacl",
            "runuser -u",
            "website-validate",
            "environment.env",
            "env_file"
        )) {
        Assert-True $rendered.Contains($required) "Deploy script is missing: $required"
    }
    Assert-True (-not $rendered.Contains("docker build")) "Deploy script must not build images."

    $syntaxOutput = & bash -n $context.DeployPath 2>&1 | Out-String
    if ($LASTEXITCODE -ne 0) {
        throw "Rendered deploy script does not parse:`n$syntaxOutput"
    }
    Write-Host "[ok] deploy script renders and parses"
}

function Test-ManifestValidator-AcceptsValidManifest {
    $context = Get-DeployTestContext
    $validPath = New-ManifestFile -Context $context -FileName "valid.json" -Overrides @{}
    $result = Invoke-ManifestValidator -Context $context -ManifestPath $validPath -Name "smoke"
    Assert-True ($result.ExitCode -eq 0) "valid manifest was rejected: $($result.Output)"
    Write-Host "[ok] valid manifest accepted"
}

function Test-ManifestValidator-RejectsReservedDomain {
    $context = Get-DeployTestContext
    $reservedPath = New-ManifestFile -Context $context -FileName "reserved.json" -Overrides @{ domains = @("vpn.co3d.eu") }
    $result = Invoke-ManifestValidator -Context $context -ManifestPath $reservedPath -Name "smoke"
    Assert-True ($result.ExitCode -ne 0) "reserved domain was accepted"
    Assert-True ($result.Output.Contains("reserved")) "reserved domain error is not explicit: $($result.Output)"
    Write-Host "[ok] reserved vpn domain is rejected"
}

function Test-ManifestValidator-RejectsDisallowedDomain {
    $context = Get-DeployTestContext
    $outsidePath = New-ManifestFile -Context $context -FileName "outside.json" -Overrides @{ domains = @("smoke.example.net") }
    $result = Invoke-ManifestValidator -Context $context -ManifestPath $outsidePath -Name "smoke"
    Assert-True ($result.ExitCode -ne 0) "outside domain was accepted"
    Assert-True ($result.Output.Contains("allowed suffixes")) "outside domain error is not explicit: $($result.Output)"
    Write-Host "[ok] domain outside policy is rejected"
}

function Test-ManifestValidator-RejectsUnknownField {
    $context = Get-DeployTestContext
    $unknownPath = New-ManifestFile -Context $context -FileName "unknown.json" -Overrides @{ privileged = $true }
    $result = Invoke-ManifestValidator -Context $context -ManifestPath $unknownPath -Name "smoke"
    Assert-True ($result.ExitCode -ne 0) "unknown manifest field was accepted"
    Write-Host "[ok] unknown manifest field is rejected"
}

function Test-ManifestValidator-RejectsOverLimitMemory {
    $context = Get-DeployTestContext
    $memoryPath = New-ManifestFile -Context $context -FileName "memory.json" -Overrides @{ runtime = @{ memory = "4g" } }
    $result = Invoke-ManifestValidator -Context $context -ManifestPath $memoryPath -Name "smoke"
    Assert-True ($result.ExitCode -ne 0) "over-limit memory was accepted"
    Assert-True ($result.Output.Contains("exceeds max")) "memory error is not explicit: $($result.Output)"
    Write-Host "[ok] runtime limit above host maximum is rejected"
}

function Test-ManifestValidator-RejectsNameMismatch {
    $context = Get-DeployTestContext
    $validPath = New-ManifestFile -Context $context -FileName "mismatch.json" -Overrides @{}
    $result = Invoke-ManifestValidator -Context $context -ManifestPath $validPath -Name "other"
    Assert-True ($result.ExitCode -ne 0) "manifest/trigger name mismatch was accepted"
    Write-Host "[ok] manifest name must match trigger name"
}

function Get-DeployTestContext {
    if ($null -ne $script:deployTestContext) {
        return $script:deployTestContext
    }

    $workRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("website-deploy-" + [guid]::NewGuid().ToString("N"))
    $websiteRoot = Join-Path $workRoot "websites"
    $renderPlaybook = Join-Path $workRoot "render.yml"
    $deployPath = Join-Path $workRoot "website-deploy"
    $validatorPath = Join-Path $workRoot "website-validate"
    $renderedSchemaPath = Join-Path $workRoot "schema.json"
    $policyPath = Join-Path $workRoot "policy.json"

    $context = [pscustomobject]@{
        WorkRoot      = $workRoot
        DeployPath    = $deployPath
        ValidatorPath = $validatorPath
    }
    $script:deployTestContext = $context

    New-Item -ItemType Directory -Path $websiteRoot -Force | Out-Null
    Copy-Item -LiteralPath $script:schemaPath -Destination $renderedSchemaPath

    $policy = @{
        domainSuffixes    = @("co3d.eu")
        reservedDomains   = @("vpn.co3d.eu")
        defaultMemory     = "256m"
        maxMemory         = "1g"
        defaultPids       = 256
        maxPids           = 512
        loopbackPortStart = 20000
        loopbackPortEnd   = 29999
        dataRoot          = $websiteRoot
        runtimeUser       = "websites"
        publishUser       = "website-publish"
        backupUser        = "website-backup"
    }
    Write-UnixText $policyPath ($policy | ConvertTo-Json -Depth 5)

    $render = @"
---
- hosts: localhost
  connection: local
  gather_facts: false
  vars_files:
    - '$script:defaultsPath'
  tasks:
    - name: Override rendered paths
      ansible.builtin.set_fact:
        add_website_data_root: '$websiteRoot'
        add_website_incoming_dir: '$websiteRoot/incoming'
        add_website_trigger_dir: '$websiteRoot/triggers'
        add_website_caddy_project_dir: '$workRoot/caddy'
        add_website_caddy_snippet_dir: '$workRoot/caddy/websites'
        add_website_policy_dir: '$workRoot/etc'
        add_website_policy_path: '$policyPath'
        add_website_schema_path: '$renderedSchemaPath'
        add_website_validator_path: '$validatorPath'
        add_website_deploy_script_path: '$deployPath'
        add_website_cron_file: '$workRoot/cron'
        add_website_log_file: '$workRoot/log'
        add_website_logrotate_file: '$workRoot/logrotate'
    - name: Render validator
      ansible.builtin.template:
        src: '$script:validatorTemplate'
        dest: '$validatorPath'
        mode: '0755'
    - name: Render deploy script
      ansible.builtin.template:
        src: '$script:deployTemplate'
        dest: '$deployPath'
        mode: '0755'
"@
    Write-UnixText $renderPlaybook $render

    $renderOutput = & ansible-playbook -i "localhost," -c local $renderPlaybook 2>&1 | Out-String
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to render website templates:`n$renderOutput"
    }

    return $context
}

function Remove-DeployTestContext {
    if ($null -eq $script:deployTestContext) {
        return
    }

    Remove-Item -LiteralPath $script:deployTestContext.WorkRoot -Recurse -Force -ErrorAction SilentlyContinue
    $script:deployTestContext = $null
}

function New-ManifestFile {
    param(
        $Context,
        [string]$FileName,
        [hashtable]$Overrides
    )

    $manifest = @{
        schemaVersion = 1
        name          = "smoke"
        port          = 8080
        domains       = @("smoke.co3d.eu")
    }
    foreach ($key in $Overrides.Keys) {
        $manifest[$key] = $Overrides[$key]
    }

    $path = Join-Path $Context.WorkRoot $FileName
    Write-UnixText $path ($manifest | ConvertTo-Json -Depth 5)
    return $path
}

function Invoke-ManifestValidator {
    param(
        $Context,
        [string]$ManifestPath,
        [string]$Name
    )

    $output = & python3 $Context.ValidatorPath $ManifestPath $Name 2>&1 | Out-String
    return [pscustomobject]@{
        Output   = $output
        ExitCode = $LASTEXITCODE
    }
}

function Assert-Command([string]$Name) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: '$Name' not found on PATH."
    }
}

function Write-UnixText([string]$Path, [string]$Content) {
    $normalized = $Content -replace "`r`n", "`n"
    [System.IO.File]::WriteAllText($Path, $normalized)
}

function Assert-True([bool]$Condition, [string]$Message) {
    if (-not $Condition) {
        throw $Message
    }
}

Main
