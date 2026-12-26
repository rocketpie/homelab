#!/usr/bin/env pwsh
#Requires -Version 7

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$editVaultScript = Join-Path $repoRoot "Edit-Vault.ps1"
$workRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("edit-vault-" + [guid]::NewGuid().ToString("N"))
$vaultDirectory = Join-Path $workRoot "inventory/host_vars/gateway1"
$vaultPath = Join-Path $vaultDirectory "vault.yml"
$toolsDirectory = Join-Path $workRoot "tools"
$vaultPasswordFile = Join-Path $toolsDirectory "vault_pass.ps1"
$testPassword = "test-vault-password"

if (-not (Get-Command "ansible-vault" -ErrorAction SilentlyContinue)) {
    throw "Missing dependency: 'ansible-vault' not found on PATH. Run this test inside the dev container."
}

$plaintext = @'
add_vpn_client_config: |
  secret: value
'@

$previousEditor = $env:EDITOR
try {
    New-Item -ItemType Directory -Path $vaultDirectory -Force | Out-Null
    New-Item -ItemType Directory -Path $toolsDirectory -Force | Out-Null
    Copy-Item -LiteralPath $editVaultScript -Destination $workRoot

    Set-Content -LiteralPath $vaultPasswordFile -Encoding utf8NoBOM -Value @"
#!/usr/bin/env pwsh
"$testPassword"
"@
    & chmod 700 $vaultPasswordFile
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to make the vault password file executable."
    }

    Set-Content -LiteralPath $vaultPath -Encoding utf8NoBOM -Value $plaintext

    # A no-op editor keeps the test non-interactive while still exercising the
    # encryption and ansible-vault edit flow.
    $env:EDITOR = "/bin/true"

    & pwsh -NoProfile (Join-Path $workRoot "Edit-Vault.ps1") gateway1
    if ($LASTEXITCODE -ne 0) {
        throw "Edit-Vault.ps1 exited with code $LASTEXITCODE for a plaintext vault."
    }

    $firstLine = Get-Content -LiteralPath $vaultPath -TotalCount 1
    if ($firstLine -notlike '$ANSIBLE_VAULT;*') {
        throw "Edit-Vault.ps1 did not encrypt the plaintext vault. First line: $firstLine"
    }

    $decrypted = @(& ansible-vault view $vaultPath --vault-password-file $vaultPasswordFile) -join "`n"
    if ($LASTEXITCODE -ne 0) {
        throw "ansible-vault view failed with exit code $LASTEXITCODE."
    }
    if ($decrypted.TrimEnd() -ne $plaintext.TrimEnd()) {
        throw "Encrypted vault content changed.`nExpected:`n$plaintext`nActual:`n$decrypted"
    }
}
finally {
    $env:EDITOR = $previousEditor
    Remove-Item -LiteralPath $workRoot -Recurse -Force -ErrorAction SilentlyContinue
}

Write-Host "verify-edit-vault-encrypt.ps1 passed"
