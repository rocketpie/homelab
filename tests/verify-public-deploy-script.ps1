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

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$roleRoot = Join-Path $repoRoot "playbooks/roles/add_website"
$defaultsPath = Join-Path $roleRoot "defaults/main.yml"
$deployTemplate = Join-Path $roleRoot "templates/website-deploy.sh.j2"
$validatorTemplate = Join-Path $roleRoot "templates/website-validate.py.j2"
$schemaPath = Join-Path $roleRoot "templates/website-schema.json"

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

function Invoke-Validator([string]$ManifestPath, [string]$Name) {
    $output = & python3 $validatorPath $ManifestPath $Name 2>&1 | Out-String
    return [pscustomobject]@{
        Output = $output
        ExitCode = $LASTEXITCODE
    }
}

Assert-Command "ansible-playbook"
Assert-Command "bash"
Assert-Command "python3"

$workRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("website-deploy-" + [guid]::NewGuid().ToString("N"))
$websiteRoot = Join-Path $workRoot "websites"
$renderPlaybook = Join-Path $workRoot "render.yml"
$deployPath = Join-Path $workRoot "website-deploy"
$validatorPath = Join-Path $workRoot "website-validate"
$renderedSchemaPath = Join-Path $workRoot "schema.json"
$policyPath = Join-Path $workRoot "policy.json"

New-Item -ItemType Directory -Path $websiteRoot -Force | Out-Null
Copy-Item -LiteralPath $schemaPath -Destination $renderedSchemaPath

$policy = @{
    domainSuffixes   = @("co3d.eu")
    reservedDomains  = @("vpn.co3d.eu")
    defaultMemory    = "256m"
    maxMemory        = "1g"
    defaultPids      = 256
    maxPids          = 512
    loopbackPortStart = 20000
    loopbackPortEnd  = 29999
    dataRoot         = $websiteRoot
    runtimeUser      = "websites"
    publishUser      = "website-publish"
    backupUser       = "website-backup"
}
Write-UnixText $policyPath ($policy | ConvertTo-Json -Depth 5)

try {
    $render = @"
---
- hosts: localhost
  connection: local
  gather_facts: false
  vars_files:
    - '$defaultsPath'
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
        src: '$validatorTemplate'
        dest: '$validatorPath'
        mode: '0755'
    - name: Render deploy script
      ansible.builtin.template:
        src: '$deployTemplate'
        dest: '$deployPath'
        mode: '0755'
"@
    Write-UnixText $renderPlaybook $render

    $renderOutput = & ansible-playbook -i "localhost," -c local $renderPlaybook 2>&1 | Out-String
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to render website templates:`n$renderOutput"
    }

    $rendered = Get-Content -LiteralPath $deployPath -Raw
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

    $syntaxOutput = & bash -n $deployPath 2>&1 | Out-String
    if ($LASTEXITCODE -ne 0) {
        throw "Rendered deploy script does not parse:`n$syntaxOutput"
    }
    Write-Host "[ok] deploy script renders and parses"

    function New-Manifest([hashtable]$Overrides) {
        $manifest = @{
            schemaVersion = 1
            name          = "smoke"
            port          = 8080
            domains       = @("smoke.co3d.eu")
        }
        foreach ($key in $Overrides.Keys) {
            $manifest[$key] = $Overrides[$key]
        }
        return $manifest
    }

    # 1. Valid manifest.
    $validPath = Join-Path $workRoot "valid.json"
    Write-UnixText $validPath ((New-Manifest @{}) | ConvertTo-Json -Depth 5)
    $result = Invoke-Validator $validPath "smoke"
    Assert-True ($result.ExitCode -eq 0) "valid manifest was rejected: $($result.Output)"
    Write-Host "[ok] valid manifest accepted"

    # 2. Reserved infrastructure domain.
    $reservedPath = Join-Path $workRoot "reserved.json"
    Write-UnixText $reservedPath ((New-Manifest @{ domains = @("vpn.co3d.eu") }) | ConvertTo-Json -Depth 5)
    $result = Invoke-Validator $reservedPath "smoke"
    Assert-True ($result.ExitCode -ne 0) "reserved domain was accepted"
    Assert-True ($result.Output.Contains("reserved")) "reserved domain error is not explicit: $($result.Output)"
    Write-Host "[ok] reserved vpn domain is rejected"

    # 3. Domain outside the allowed suffix.
    $outsidePath = Join-Path $workRoot "outside.json"
    Write-UnixText $outsidePath ((New-Manifest @{ domains = @("smoke.example.net") }) | ConvertTo-Json -Depth 5)
    $result = Invoke-Validator $outsidePath "smoke"
    Assert-True ($result.ExitCode -ne 0) "outside domain was accepted"
    Assert-True ($result.Output.Contains("allowed suffixes")) "outside domain error is not explicit: $($result.Output)"
    Write-Host "[ok] domain outside policy is rejected"

    # 4. Unknown manifest field.
    $unknownPath = Join-Path $workRoot "unknown.json"
    Write-UnixText $unknownPath ((New-Manifest @{ privileged = $true }) | ConvertTo-Json -Depth 5)
    $result = Invoke-Validator $unknownPath "smoke"
    Assert-True ($result.ExitCode -ne 0) "unknown manifest field was accepted"
    Write-Host "[ok] unknown manifest field is rejected"

    # 5. Runtime limit above host maximum.
    $memoryPath = Join-Path $workRoot "memory.json"
    Write-UnixText $memoryPath ((New-Manifest @{ runtime = @{ memory = "4g" } }) | ConvertTo-Json -Depth 5)
    $result = Invoke-Validator $memoryPath "smoke"
    Assert-True ($result.ExitCode -ne 0) "over-limit memory was accepted"
    Assert-True ($result.Output.Contains("exceeds max")) "memory error is not explicit: $($result.Output)"
    Write-Host "[ok] runtime limit above host maximum is rejected"

    # 6. Trigger name must match the manifest name.
    $result = Invoke-Validator $validPath "other"
    Assert-True ($result.ExitCode -ne 0) "manifest/trigger name mismatch was accepted"
    Write-Host "[ok] manifest name must match trigger name"

    Write-Host "website deploy verification passed"
}
finally {
    Remove-Item -LiteralPath $workRoot -Recurse -Force -ErrorAction SilentlyContinue
}
