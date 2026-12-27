#!/usr/bin/env pwsh
#Requires -Version 7

# Verifies that tools/render-vault-template.py redacts secret values,
# preserves YAML layout, and validates marked '# vault-redact: template'
# values against their committed template comments.

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$script:repoRoot = Join-Path $PSScriptRoot ".."
$script:python = if ($env:ANSIBLE_PYTHON) {
    $env:ANSIBLE_PYTHON
}
else {
    "python3"
}
$script:renderer = Join-Path $script:repoRoot "tools/render-vault-template.py"

function Main {
    Test-Python-Available
    Test-VaultTemplateRenderer-PreservesBlankLinesAndBlockScalarStyle
    Test-VaultTemplateRenderer-UsesTemplateMarkersWithMultiplePlaceholders
    Test-VaultTemplateRenderer-FailsOnTemplateMismatch
    Write-Host "verify-vault-template-render.ps1 passed"
}

function Test-Python-Available {
    if (-not (Test-Path -LiteralPath $script:python) -and -not (Get-Command $script:python -ErrorAction SilentlyContinue)) {
        throw "Python not found. Run this test inside the dev container."
    }
}

function Invoke-Renderer {
    param(
        [string]$InputText,
        [AllowNull()]
        [string]$ExistingTemplate = $null
    )

    $previousTemplate = $env:HOMELAB_VAULT_TEMPLATE
    try {
        if ($null -eq $ExistingTemplate) {
            Remove-Item -Path "Env:HOMELAB_VAULT_TEMPLATE" -ErrorAction SilentlyContinue
        }
        else {
            $env:HOMELAB_VAULT_TEMPLATE = $ExistingTemplate
        }

        $output = @($InputText | & $script:python $script:renderer)
        return [pscustomobject]@{
            ExitCode = $LASTEXITCODE
            Output   = ($output -join "`n")
        }
    }
    finally {
        if ($null -eq $previousTemplate) {
            Remove-Item -Path "Env:HOMELAB_VAULT_TEMPLATE" -ErrorAction SilentlyContinue
        }
        else {
            $env:HOMELAB_VAULT_TEMPLATE = $previousTemplate
        }
    }
}

function Test-VaultTemplateRenderer-PreservesBlankLinesAndBlockScalarStyle {
    $inputText = @'
host_user_passwords:
  networker: super-secret

add_vpn_client_config: |
  [Interface]
  PrivateKey = top-secret

  [Peer]
  PublicKey = other-secret

add_restic_server_htpasswd_entries:
  - user: archivar
    password: restic-secret
'@

    $expected = @'
host_user_passwords:
  networker: "SECRET_VALUE_HERE"

add_vpn_client_config: |
  SECRET_VALUE_HERE

add_restic_server_htpasswd_entries:
  - user: "SECRET_VALUE_HERE"
    password: "SECRET_VALUE_HERE"
'@

    $expected = $expected.TrimEnd("`r", "`n")
    $result = Invoke-Renderer -InputText $inputText
    if ($result.ExitCode -ne 0) {
        throw "Renderer exited with code $($result.ExitCode)"
    }

    Assert-Equal -Actual $result.Output -Expected $expected -Message "Vault template renderer should redact all scalar values, preserve blank lines, and preserve block scalar style."
}

function Test-VaultTemplateRenderer-UsesTemplateMarkersWithMultiplePlaceholders {
    $inputText = @'
add_rclone_remote_config_content: | # vault-redact: template
  [pCloud]
  type = pcloud
  token = {"access_token":"real-token","token_type":"bearer","expiry":"0001-01-01T00:00:00Z"}
  hostname = eapi.pcloud.com

add_vpn_client_config: | # vault-redact: template
  [Interface]
  Address = 10.13.0.10/32
  PrivateKey = real-private-key

  [Peer]
  PublicKey = real-public-key
  AllowedIPs = 10.13.0.0/24
  Endpoint = vpn.example:51820

add_monitoring_smtp: # vault-redact: template
   host: "real-smtp.example.org"
   port: 465
   scheme: smtps
   user: "real-user@example.org"
   pass: "real-pass"
   from: "Homelab Monitoring <real-sender@example.org>"
'@

    $existingTemplate = @'
add_rclone_remote_config_content: | # vault-redact: template
  [pCloud]
  type = pcloud
  token = {"access_token":"SECRET_VALUE_HERE","token_type":"bearer","expiry":"0001-01-01T00:00:00Z"}
  hostname = eapi.pcloud.com

add_vpn_client_config: | # vault-redact: template
  [Interface]
  Address = SECRET_VALUE_HERE
  PrivateKey = SECRET_VALUE_HERE

  [Peer]
  PublicKey = SECRET_VALUE_HERE
  AllowedIPs = 10.13.0.0/24
  Endpoint = vpn.example:51820

add_monitoring_smtp: # vault-redact: template
  host: "SECRET_VALUE_HERE"
  port: "SECRET_VALUE_HERE"
  scheme: SECRET_VALUE_HERE
  user: "SECRET_VALUE_HERE"
  pass: "SECRET_VALUE_HERE"
  from: "SECRET_VALUE_HERE"
'@

    $expected = $existingTemplate.TrimEnd("`r", "`n")
    $result = Invoke-Renderer -InputText $inputText -ExistingTemplate $existingTemplate
    if ($result.ExitCode -ne 0) {
        throw "Renderer exited with code $($result.ExitCode)"
    }

    Assert-Equal -Actual $result.Output -Expected $expected -Message "Vault template renderer should use marked templates and support multiple placeholders per value."
}

function Test-VaultTemplateRenderer-FailsOnTemplateMismatch {
    $inputText = @'
add_rclone_remote_config_content: | # vault-redact: template
  [pCloud]
  type = pcloud
  token = {"access_token":"real-token","token_type":"bearer","expiry":"0001-01-01T00:00:00Z"}
  hostname = changed.example.com
'@

    $existingTemplate = @'
add_rclone_remote_config_content: | # vault-redact: template
  [pCloud]
  type = pcloud
  token = {"access_token":"SECRET_VALUE_HERE","token_type":"bearer","expiry":"0001-01-01T00:00:00Z"}
  hostname = eapi.pcloud.com
'@

    $errorFile = Join-Path ([System.IO.Path]::GetTempPath()) ("vault-template-error-" + [guid]::NewGuid().ToString("N"))
    try {
        $previousTemplate = $env:HOMELAB_VAULT_TEMPLATE
        try {
            $env:HOMELAB_VAULT_TEMPLATE = $existingTemplate
            $output = @($inputText | & $script:python $script:renderer 2>$errorFile)
        }
        finally {
            if ($null -eq $previousTemplate) {
                Remove-Item -Path "Env:HOMELAB_VAULT_TEMPLATE" -ErrorAction SilentlyContinue
            }
            else {
                $env:HOMELAB_VAULT_TEMPLATE = $previousTemplate
            }
        }

        if ($LASTEXITCODE -eq 0) {
            throw "Renderer should fail when a marked vault value does not match its template comment."
        }

        $errorText = if (Test-Path -LiteralPath $errorFile) { Get-Content -LiteralPath $errorFile -Raw } else { "" }
        if ($errorText -notmatch "add_rclone_remote_config_content") {
            throw "Renderer error should identify the mismatched vault key. Actual error:`n$errorText"
        }
        if (($output -join "`n") -match "real-token") {
            throw "Renderer leaked a vault value in stdout on template mismatch."
        }
    }
    finally {
        Remove-Item -LiteralPath $errorFile -Force -ErrorAction SilentlyContinue
    }
}

function Assert-Equal {
    param(
        [string]$Actual,
        [string]$Expected,
        [string]$Message
    )

    if ($Actual -ceq $Expected) {
        return
    }

    throw "$Message`nExpected:`n$Expected`nActual:`n$Actual"
}

Main
