#!/usr/bin/env pwsh
#Requires -Version 7

[CmdletBinding(DefaultParameterSetName = "Default")]
param(
    [Parameter(ParameterSetName = "Switch", Mandatory, Position = 0)]
    [ArgumentCompleter({
        param($commandName, $parameterName, $wordToComplete, $commandAst, $fakeBoundParameters)

        $root = if ([string]::IsNullOrWhiteSpace($env:HOMELAB_ENVIRONMENT_STORE)) {
            Join-Path $HOME ".homelab/environments"
        }
        else {
            $env:HOMELAB_ENVIRONMENT_STORE
        }

        if (-not (Test-Path -LiteralPath $root)) { return }

        Get-ChildItem -LiteralPath $root -Directory -ErrorAction SilentlyContinue |
        Where-Object {
            $_.Name -match "^[A-Za-z0-9][A-Za-z0-9_-]*$" -and
            $_.Name -like "$wordToComplete*"
        } |
        Sort-Object Name |
        ForEach-Object { $_.Name }
    })]
    [string]$Environment,

    [Parameter(ParameterSetName = "Switch")]
    [switch]$RememberMe,

    [Parameter(ParameterSetName = "Switch")]
    [Parameter(ParameterSetName = "Clear")]
    [switch]$Force,

    [Parameter(ParameterSetName = "Save")]
    [switch]$Save,

    [Parameter(ParameterSetName = "Clear")]
    [switch]$Clear,

    [Parameter(ParameterSetName = "Help")]
    [switch]$Help
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$script:EnvRoot = if ([string]::IsNullOrWhiteSpace($env:HOMELAB_ENVIRONMENT_STORE)) {
    Join-Path $HOME ".homelab/environments"
}
else {
    $env:HOMELAB_ENVIRONMENT_STORE
}

$script:RuntimeDirName = if ([string]::IsNullOrWhiteSpace($env:HOMELAB_RUNTIME_DIRNAME)) {
    "homelab"
}
else {
    $env:HOMELAB_RUNTIME_DIRNAME
}

if ($script:RuntimeDirName -notmatch "^[A-Za-z0-9][A-Za-z0-9_-]*$") {
    throw "Invalid runtime directory name '$($script:RuntimeDirName)'. Use letters, digits, '-' and '_'."
}

$script:RuntimeRoot = Join-Path "/dev/shm" $script:RuntimeDirName

# Host-only control data. This directory is deliberately not mounted into the
# container, so the container cannot rewrite the PID or active state.
$script:ControlDir = Join-Path $RuntimeRoot "control"

# Container-visible runtime data. It must stay writable so the container can
# connect to the Unix socket and read the vault password.
$script:RuntimeDir = Join-Path $RuntimeRoot "homelab-active"

$repoRoot = $PSScriptRoot
$statePath = Join-Path $ControlDir "active-environment.json"
# Host-only persistent record of which environment owns the repository vaults.
# It survives a reboot so vaults can still be attributed after tmpfs is cleared.
$loadedStatePath = Join-Path (Join-Path $HOME ".homelab/state") "active-environment.json"
$publishedStatePath = Join-Path $RuntimeDir "homelab-environment.json"
$vaultPasswordPath = Join-Path $RuntimeDir "vault_pass"
$agentSocketPath = Join-Path $RuntimeDir "active.sock"
$agentPidPath = Join-Path $ControlDir "active.pid"
# ssh-add executes SSH_ASKPASS, so this helper must not live on a noexec tmpfs.
# It contains no secret; it reads the serialized value from a HOMELAB_KEY_* var.
$sshAskPassPath = Join-Path (Join-Path $HOME ".homelab/bin") "ssh-askpass.sh"
$containerVaultPasswordPath = "~/.homelab-active/vault_pass"
$containerAgentSocketPath = "~/.homelab-active/active.sock"
$forceEnabled = $PSBoundParameters.ContainsKey("Force") -and $Force

function Main {
    switch ($PSCmdlet.ParameterSetName) {
        "Switch" {
            Invoke-Switch
        }
        "Save" {
            Invoke-Save
        }
        "Clear" {
            Invoke-Clear
        }
        "Help" {
            Write-Help
        }
        default {
            Invoke-Default
        }
    }
}

function Invoke-Default {
    Write-Help
    Write-Host ""

    Assert-Host

    Write-Host "Available environments:"
    Invoke-List
    Write-Host ""
    Write-Host "Current status:"
    Invoke-Status
}

function Write-Help {
    Write-Host "Run this on the container host, not inside the dev container."
    Write-Host "Usage:"
    Write-Host "  pwsh Set-Environment.ps1"
    Write-Host "  pwsh Set-Environment.ps1 [-Environment] <name> [-Force] [-RememberMe]"
    Write-Host "  pwsh Set-Environment.ps1 -Save"
    Write-Host "  pwsh Set-Environment.ps1 -Clear [-Force]"
    Write-Host "  pwsh Set-Environment.ps1 -Help"
    Write-Host ""
    Write-Host "Environment variables:"
    Write-Host "  HOMELAB_ENVIRONMENT_STORE  Override the environment store"
    Write-Host "current environment store: $EnvRoot"
    Write-Host ""
    Write-Host "Options:"
    Write-Host "  -Environment <name>  Switch to an environment; auto-create it if missing. Saves the current repository vaults first."
    Write-Host "  -Save                Save the current repository vaults into the loaded environment store and stay active."
    Write-Host "  -Clear               Remove repository vaults, stop the agent, and clear the loaded environment. Does not save."
    Write-Host "  -Force               With -Clear: discard pending vault changes. With -Environment: override unknown orphaned repo vaults."
    Write-Host ""
    Write-Host "Switching from an existing environment:"
    Write-Host "  Saves the current repository vaults to its store, then loads the target."
    Write-Host "  If saving fails, the repository is left unchanged."
    Write-Host "  To discard changes instead, run '-Clear -Force' first, then switch."
    Write-Host ""
    Write-Host "Clearing an environment:"
    Write-Host "  -Clear refuses when pending vault changes exist. Run -Save first, or use '-Clear -Force' to discard them."
    Write-Host ""
    Write-Host "Advanced Options:"
    Write-Host "  -RememberMe          Remember entered vault and SSH passphrases for this host session"
}

function Assert-Host {
    $inContainer = (Test-Path -LiteralPath "/.dockerenv") -or (Test-Path -LiteralPath "/run/.containerenv")
    if (-not $inContainer) {
        $cgroupPath = "/proc/1/cgroup"
        if (Test-Path -LiteralPath $cgroupPath) {
            $cgroup = Get-Content -LiteralPath $cgroupPath -Raw -ErrorAction SilentlyContinue
            if ($cgroup -match "(docker|containerd|kubepods)") {
                $inContainer = $true
            }
        }
    }

    $dockerCommand = Get-Command "docker" -ErrorAction SilentlyContinue
    $homelabRoot = Join-Path $HOME ".homelab"
    if ($inContainer -or ($null -eq $dockerCommand -and -not (Test-Path -LiteralPath $homelabRoot))) {
        throw "Set-Environment.ps1 must run on the container host, not inside the dev container. The host owns ~/.homelab and the tmpfs runtime at '$RuntimeRoot'."
    }
}

function Initialize-RuntimeDir {
    if (-not $IsLinux) {
        throw "The active environment runtime directory requires a Linux container host (eg. WSL)."
    }

    foreach ($directory in @($RuntimeRoot, $ControlDir, $RuntimeDir)) {
        New-Item -ItemType Directory -Force -Path $directory | Out-Null
        & chmod 700 $directory
        if ($LASTEXITCODE -ne 0) {
            throw "Could not set permissions on '$directory'."
        }
    }

    $fileSystemType = ""
    try {
        $fileSystemType = (& stat -f -c %T $RuntimeRoot).Trim()
    }
    catch {
        $fileSystemType = ""
    }

    if ($fileSystemType -ne "tmpfs") {
        throw "Runtime directory '$RuntimeRoot' is not tmpfs (detected '$fileSystemType'). /dev/shm must be mounted as tmpfs; fix the host mount instead of overriding the runtime root."
    }
}

function Set-PrivateFileMode([string]$Path) {
    if ($IsLinux -or $IsMacOS) {
        & chmod 600 $Path
        if ($LASTEXITCODE -ne 0) {
            throw "Could not set permissions on '$Path'."
        }
    }
}

function Get-EnvironmentDir([string]$Name) {
    if ($Name -notmatch "^[A-Za-z0-9][A-Za-z0-9_-]*$") {
        throw "Invalid environment name '$Name'. Use letters, digits, '-' and '_'."
    }
    return Join-Path $EnvRoot $Name
}

function Resolve-EnvironmentName([string]$Name) {
    if (-not (Test-Path -LiteralPath $EnvRoot)) {
        return $Name
    }

    $environmentDirs = @(Get-ChildItem -LiteralPath $EnvRoot -Directory -ErrorAction SilentlyContinue)

    $exactMatch = $environmentDirs | Where-Object { $_.Name -ceq $Name } | Select-Object -First 1
    if ($null -ne $exactMatch) {
        return $exactMatch.Name
    }

    $candidates = @($environmentDirs | Where-Object { $_.Name -ieq $Name })
    if ($candidates.Count -eq 0) {
        return $Name
    }
    if ($candidates.Count -gt 1) {
        $names = ($candidates.Name | Sort-Object) -join ", "
        throw "Environment name '$Name' is ambiguous. Matching environments: $names."
    }

    return $candidates[0].Name
}

function Get-ActiveState {
    if (-not (Test-Path -LiteralPath $statePath)) {
        return $null
    }

    $raw = Get-Content -LiteralPath $statePath -Raw
    if ([string]::IsNullOrWhiteSpace($raw)) {
        return $null
    }
    return $raw | ConvertFrom-Json
}

function Set-LoadedState([string]$Environment, [object[]]$ManagedVaults = @(), [string]$LoadedAt = "") {
    $loadedStateDirectory = Split-Path -Parent $loadedStatePath
    New-Item -ItemType Directory -Force -Path $loadedStateDirectory | Out-Null
    if ($IsLinux -or $IsMacOS) {
        & chmod 700 $loadedStateDirectory
        if ($LASTEXITCODE -ne 0) {
            throw "Could not set permissions on '$loadedStateDirectory'."
        }
    }

    if ([string]::IsNullOrWhiteSpace($LoadedAt)) {
        $LoadedAt = (Get-Date).ToUniversalTime().ToString("o")
    }

    $state = [ordered]@{
        environment   = $Environment
        loadedAt      = $LoadedAt
        updatedAt     = (Get-Date).ToUniversalTime().ToString("o")
        managedVaults = @($ManagedVaults)
    }
    Write-JsonFile $loadedStatePath $state
}

function Remove-LoadedState {
    Remove-Item -LiteralPath $loadedStatePath -Force -ErrorAction SilentlyContinue
}

function Get-LoadedState {
    if (Test-Path -LiteralPath $loadedStatePath) {
        $raw = Get-Content -LiteralPath $loadedStatePath -Raw
        if (-not [string]::IsNullOrWhiteSpace($raw)) {
            return $raw | ConvertFrom-Json
        }
    }

    # Migrate an existing live runtime state into the persistent record.
    $activeState = Get-ActiveState
    if ($null -ne $activeState -and -not [string]::IsNullOrWhiteSpace($activeState.environment)) {
        Set-LoadedState $activeState.environment @($activeState.managedVaults) ([string]$activeState.updatedAt)
        return Get-LoadedState
    }

    return $null
}

function Test-ActiveRuntime([object]$ActiveState) {
    if ($null -eq $ActiveState) {
        return $false
    }
    return (Test-Path -LiteralPath $publishedStatePath) -and (Test-Path -LiteralPath $agentSocketPath)
}

function Get-RepoVaultFiles {
    return @(
        Get-ChildItem -LiteralPath $repoRoot -Recurse -File -Filter "vault.yml" -ErrorAction SilentlyContinue |
        Where-Object { $_.FullName -notmatch "[\\/](\.git|node_modules)[\\/]" }
    )
}

function Get-EnvironmentVaultFiles([string]$EnvDir) {
    $repoVaultsDir = Join-Path $EnvDir "repo"
    if (-not (Test-Path -LiteralPath $repoVaultsDir)) {
        return @()
    }

    return @(
        Get-ChildItem -LiteralPath $repoVaultsDir -Recurse -File -Filter "vault.yml" -ErrorAction SilentlyContinue
    )
}

function Assert-NoOrphanedRepository([object]$LoadedState, [object[]]$RepoVaults) {
    if ($null -ne $LoadedState) {
        return
    }

    $vaultCount = @($RepoVaults).Count
    if ($vaultCount -eq 0) {
        return
    }

    if ($forceEnabled) {
        Write-Warning "Repository contains $vaultCount encrypted vault.yml file(s) but no loaded environment record was found. Continuing because -Force was supplied; these vault files will be discarded."
        return
    }

    throw "Repository contains $vaultCount encrypted vault.yml file(s) but no loaded environment record was found at '$loadedStatePath'. The script will not guess which environment owned them. Re-run with -Force to discard them, or move the vault files into their environment store first."
}

function Get-VaultFileHash([string]$Path) {
    return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash
}

function Get-VaultChanges([string]$EnvDir) {
    $repoHashes = @{}
    foreach ($vault in (Get-RepoVaultFiles)) {
        $relative = Get-RelativePath $repoRoot $vault.FullName
        $repoHashes[$relative] = Get-VaultFileHash $vault.FullName
    }

    $storeHashes = @{}
    $repoVaultsDir = Join-Path $EnvDir "repo"
    foreach ($vault in (Get-EnvironmentVaultFiles $EnvDir)) {
        $relative = Get-RelativePath $repoVaultsDir $vault.FullName
        $storeHashes[$relative] = Get-VaultFileHash $vault.FullName
    }

    $added = @()
    $modified = @()
    $removed = @()

    foreach ($relative in $repoHashes.Keys) {
        if (-not $storeHashes.ContainsKey($relative)) {
            $added += $relative
        }
        elseif ($repoHashes[$relative] -ne $storeHashes[$relative]) {
            $modified += $relative
        }
    }

    foreach ($relative in $storeHashes.Keys) {
        if (-not $repoHashes.ContainsKey($relative)) {
            $removed += $relative
        }
    }

    $added = @($added | Sort-Object)
    $modified = @($modified | Sort-Object)
    $removed = @($removed | Sort-Object)
    return [pscustomobject]@{
        Added      = $added
        Modified   = $modified
        Removed    = $removed
        HasChanges = (($added.Count + $modified.Count + $removed.Count) -gt 0)
    }
}

function Get-VaultChangesText([object]$Changes) {
    $lines = @()
    foreach ($path in $Changes.Added) {
        $lines += "  added: $path"
    }
    foreach ($path in $Changes.Modified) {
        $lines += "  modified: $path"
    }
    foreach ($path in $Changes.Removed) {
        $lines += "  removed: $path"
    }
    return ($lines -join "`n")
}

function Assert-Encrypted([string]$FilePath) {
    $firstLine = Get-Content -LiteralPath $FilePath -TotalCount 1 -ErrorAction Stop
    if ($firstLine -notlike '$ANSIBLE_VAULT;*') {
        throw "Refusing plaintext vault file '$FilePath'. Encrypt it with ansible-vault before switching environments."
    }
}

function Get-RelativePath([string]$BasePath, [string]$Path) {
    return [System.IO.Path]::GetRelativePath($BasePath, $Path)
}

function Copy-RepoVaultsToEnvironment([string]$EnvDir) {
    $repoVaultsDir = Join-Path $EnvDir "repo"
    New-Item -ItemType Directory -Force -Path $repoVaultsDir | Out-Null

    $pathComparer = if ($IsLinux) {
        [System.StringComparer]::Ordinal
    }
    else {
        [System.StringComparer]::OrdinalIgnoreCase
    }
    $relativePaths = [System.Collections.Generic.HashSet[string]]::new($pathComparer)

    foreach ($vault in (Get-RepoVaultFiles)) {
        Assert-Encrypted $vault.FullName
        $relative = Get-RelativePath $repoRoot $vault.FullName
        [void]$relativePaths.Add($relative)
        $destination = Join-Path $repoVaultsDir $relative
        New-Item -ItemType Directory -Force -Path (Split-Path -Parent $destination) | Out-Null
        Copy-Item -LiteralPath $vault.FullName -Destination $destination -Force
    }

    # Mirror the repository: vaults removed from the repository are also removed
    # from the environment store so a removal persists across switches.
    foreach ($vault in (Get-EnvironmentVaultFiles $EnvDir)) {
        $relative = Get-RelativePath $repoVaultsDir $vault.FullName
        if (-not $relativePaths.Contains($relative)) {
            Remove-Item -LiteralPath $vault.FullName -Force
        }
    }
}

function Remove-RepoVaults {
    foreach ($repoVault in (Get-RepoVaultFiles)) {
        Remove-Item -LiteralPath $repoVault.FullName -Force
    }
}

function Copy-EnvironmentVaultsToRepo([string]$EnvDir) {
    $targetVaults = Get-EnvironmentVaultFiles $EnvDir
    foreach ($vault in $targetVaults) {
        Assert-Encrypted $vault.FullName
    }

    Remove-RepoVaults

    $repoVaultsDir = Join-Path $EnvDir "repo"
    $relativePaths = @()
    foreach ($vault in $targetVaults) {
        $relative = Get-RelativePath $repoVaultsDir $vault.FullName
        $relativePaths += $relative
        $destination = Join-Path $repoRoot $relative
        New-Item -ItemType Directory -Force -Path (Split-Path -Parent $destination) | Out-Null
        Copy-Item -LiteralPath $vault.FullName -Destination $destination -Force
    }

    return @($relativePaths)
}

function Get-EnvironmentKey([string]$EnvDir) {
    $sshDir = Join-Path $EnvDir "ssh"
    $privateKey = Join-Path $sshDir "ansible"
    $publicKey = Join-Path $sshDir "ansible.pub"

    if (-not (Test-Path -LiteralPath $privateKey)) {
        throw "Missing private key: $privateKey"
    }
    if (-not (Test-Path -LiteralPath $publicKey)) {
        throw "Missing public key: $publicKey"
    }

    return [pscustomobject]@{
        PrivateKey = $privateKey
        PublicKey = $publicKey
    }
}

function Stop-Agent {
    if (Test-Path -LiteralPath $agentPidPath) {
        $rawPid = (Get-Content -LiteralPath $agentPidPath -Raw).Trim()
        if ($rawPid -match "^\d+$") {
            $process = Get-Process -Id ([int]$rawPid) -ErrorAction SilentlyContinue
            if ($null -ne $process -and $process.ProcessName -eq "ssh-agent") {
                Stop-Process -Id ([int]$rawPid) -Force -ErrorAction SilentlyContinue
            }
        }
        Remove-Item -LiteralPath $agentPidPath -Force -ErrorAction SilentlyContinue
    }

    Remove-Item -LiteralPath $agentSocketPath -Force -ErrorAction SilentlyContinue
    Remove-Item Env:SSH_AUTH_SOCK -ErrorAction SilentlyContinue
    Remove-Item Env:SSH_AGENT_PID -ErrorAction SilentlyContinue
}

function Start-Agent(
    [string]$PrivateKeyPath,
    [string]$PublicKeyPath,
    [string]$Passphrase = "",
    [string]$PassphraseCacheVariable = "",
    [switch]$PassphraseFromCache,
    [switch]$RememberPassphrase
) {
    foreach ($command in @("ssh-agent", "ssh-add", "ssh-keygen")) {
        if (-not (Get-Command $command -ErrorAction SilentlyContinue)) {
            throw "Missing dependency: '$command' not found on PATH."
        }
    }

    if ([string]::IsNullOrEmpty($Passphrase) -and (Test-PrivateKeyEncrypted $PrivateKeyPath)) {
        throw "The environment SSH key is encrypted, but no passphrase was supplied."
    }

    Stop-Agent
    New-Item -ItemType Directory -Force -Path $RuntimeDir | Out-Null

    $agentOutput = & ssh-agent -a $agentSocketPath 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "Could not start ssh-agent: $($agentOutput | Out-String)"
    }

    $agentOutputText = $agentOutput | Out-String
    if ($agentOutputText -notmatch "SSH_AGENT_PID=(\d+)") {
        Stop-Agent
        throw "Could not determine ssh-agent PID from: $agentOutputText"
    }
    $agentPid = [int]$matches[1]
    Set-Content -LiteralPath $agentPidPath -Value $agentPid -Encoding utf8NoBOM
    Set-PrivateFileMode $agentPidPath

    $env:SSH_AUTH_SOCK = $agentSocketPath
    $env:SSH_AGENT_PID = "$agentPid"

    $keepPassphrase = $RememberPassphrase -or $PassphraseFromCache
    $sshAddExitCode = Invoke-SshAdd $PrivateKeyPath $Passphrase $PassphraseCacheVariable $keepPassphrase
    if ($sshAddExitCode -ne 0) {
        Stop-Agent
        throw "ssh-add could not load the environment SSH key. The passphrase may be wrong."
    }

    $fingerprintOutput = & ssh-keygen -lf $PublicKeyPath
    if ($LASTEXITCODE -ne 0) {
        Stop-Agent
        throw "Could not read the environment SSH public key: $PublicKeyPath"
    }
    $fingerprint = (($fingerprintOutput | Select-Object -First 1) -split "\s+")[1]

    $loadedKeys = & ssh-add -l 2>$null
    if ($LASTEXITCODE -ne 0) {
        Stop-Agent
        throw "ssh-agent did not report a loaded key."
    }
    if (-not ($loadedKeys | Where-Object { $_ -match [regex]::Escape($fingerprint) })) {
        Stop-Agent
        throw "The loaded SSH key does not match '$PublicKeyPath'."
    }

    return $fingerprint
}

function Read-VaultPassword([string]$Name, [string]$CacheEnvironment = "", [switch]$RememberMe) {
    if ([string]::IsNullOrWhiteSpace($CacheEnvironment)) {
        $CacheEnvironment = $Name
    }

    $rememberedPassword = Get-RememberedSecret $CacheEnvironment "vault"
    if ($null -ne $rememberedPassword) {
        Write-Host "Using the remembered Ansible Vault password for '$CacheEnvironment'."
        return $rememberedPassword
    }

    $securePassword = Read-Host -Prompt "Ansible Vault password for '$Name'?" -AsSecureString
    $plainPassword = ConvertFrom-SecureStringPlain $securePassword
    if ([string]::IsNullOrWhiteSpace($plainPassword)) {
        throw "No vault password supplied."
    }

    if ($RememberMe -and (Set-RememberedSecret $CacheEnvironment "vault" $plainPassword)) {
        Write-Host "Remembered the Ansible Vault password for '$CacheEnvironment' in this host session."
    }
    return $plainPassword
}

function Write-ActiveVaultPassword([string]$PlainPassword) {
    $tempPath = "$vaultPasswordPath.new"
    [System.IO.File]::WriteAllText($tempPath, $PlainPassword, [System.Text.UTF8Encoding]::new($false))
    Set-PrivateFileMode $tempPath
    Move-Item -LiteralPath $tempPath -Destination $vaultPasswordPath -Force
    Set-PrivateFileMode $vaultPasswordPath
}

function Write-JsonFile([string]$Path, $Value) {
    $tempPath = "$Path.new"
    $json = $Value | ConvertTo-Json -Depth 5
    [System.IO.File]::WriteAllText($tempPath, $json, [System.Text.UTF8Encoding]::new($false))
    Set-PrivateFileMode $tempPath
    Move-Item -LiteralPath $tempPath -Destination $Path -Force
    Set-PrivateFileMode $Path
}

function New-Environment([string]$Name) {
    $envDir = Get-EnvironmentDir $Name
    if (Test-Path -LiteralPath $envDir) {
        Write-Host "Environment '$Name' already exists; leaving it unchanged."
        return
    }

    New-Item -ItemType Directory -Force -Path (Join-Path $envDir "repo") | Out-Null
    New-Item -ItemType Directory -Force -Path (Join-Path $envDir "ssh") | Out-Null
    & chmod 700 $envDir
    & chmod 700 (Join-Path $envDir "repo")
    & chmod 700 (Join-Path $envDir "ssh")

    Write-Host "Created environment '$Name' at $envDir"
    Write-Host "Add a key: ssh-keygen -t ed25519 -f $(Join-Path $envDir "ssh/ansible") -C ansible"
    Write-Host "Add encrypted vaults under $(Join-Path $envDir "repo") using repo-relative paths."
}

function Invoke-List {
    if (-not (Test-Path -LiteralPath $EnvRoot)) {
        Write-Host "No environments found in $EnvRoot"
        return
    }

    $loadedState = Get-LoadedState
    $activeState = Get-ActiveState
    foreach ($environmentDir in (Get-ChildItem -LiteralPath $EnvRoot -Directory | Sort-Object Name)) {
        $activeMarker = ""
        if ($null -ne $loadedState -and $loadedState.environment -eq $environmentDir.Name) {
            $activeMarker = if ($null -ne $activeState -and $activeState.environment -eq $environmentDir.Name -and (Test-ActiveRuntime $activeState)) { " (active)" } else { " (loaded)" }
        }
        $vaultCount = @(Get-EnvironmentVaultFiles $environmentDir.FullName).Count
        $keyExists = Test-Path -LiteralPath (Join-Path $environmentDir.FullName "ssh/ansible")
        Write-Host ("{0}{1}  vaults={2} key={3}" -f $environmentDir.Name, $activeMarker, $vaultCount, $keyExists)
    }
}

function Invoke-Status {
    $activeState = Get-ActiveState
    $loadedState = Get-LoadedState
    $repoVaults = @(Get-RepoVaultFiles)
    $rememberedSecretCount = @(Get-ChildItem Env: | Where-Object { $_.Name -like "HOMELAB_KEY_*" }).Count
    Write-Host "Remembered secrets: $rememberedSecretCount"

    if ($null -eq $loadedState) {
        Write-Host "No loaded environment."
        if ($repoVaults.Count -gt 0) {
            if ($forceEnabled) {
                Write-Host "Repository contains $($repoVaults.Count) encrypted vault.yml file(s) with no loaded environment record."
            }
            else {
                Write-Warning "Repository contains $($repoVaults.Count) encrypted vault.yml file(s) but no loaded environment record was found. Re-run with -Force to discard them, or move the vault files into their environment store first."
            }
        }
        return
    }

    $environment = $loadedState.environment
    Write-Host "Loaded environment: $environment"
    Write-Host "Loaded at: $($loadedState.loadedAt)"
    Write-Host "Managed vaults: $(@($loadedState.managedVaults).Count)"
    Write-Host "Persistent state file: $loadedStatePath"

    $environmentDir = Get-EnvironmentDir $environment
    if (-not (Test-Path -LiteralPath $environmentDir)) {
        Write-Warning "Loaded environment directory is missing: $environmentDir"
    }
    else {
        $changes = Get-VaultChanges $environmentDir
        if ($changes.HasChanges) {
            $details = Get-VaultChangesText $changes
            Write-Warning "Pending vault changes for environment '$environment':`n$details`nRun 'pwsh Set-Environment.ps1 -Save' to save them, or 'pwsh Set-Environment.ps1 -Clear -Force' to discard them."
        }
        else {
            Write-Host "Pending vault changes: none (repository matches environment store)."
        }
    }

    if (-not (Test-ActiveRuntime $activeState)) {
        Write-Host "Runtime: not active in this boot."
        Write-Host "Run 'pwsh Set-Environment.ps1 -Environment $environment' to reactivate it."
        return
    }

    Write-Host "Runtime root: $RuntimeRoot"
    Write-Host "Generation: $($activeState.generation)"
    Write-Host "Updated: $($activeState.updatedAt)"
    Write-Host "Vault password file: $vaultPasswordPath (exists: $(Test-Path -LiteralPath $vaultPasswordPath))"
    Write-Host "SSH agent socket: $agentSocketPath (exists: $(Test-Path -LiteralPath $agentSocketPath))"
    Write-Host "Published state file: $publishedStatePath (exists: $(Test-Path -LiteralPath $publishedStatePath))"
    Write-Host "SSH public key: $(if ($activeState.sshPublicKey) { 'present' } else { 'missing' })"
    if ($activeState.sshPublicKey) {
        Write-Host "KEY='$($activeState.sshPublicKey)'"
    }

    if (Test-Path -LiteralPath $agentPidPath) {
        Write-Host "SSH agent PID: $((Get-Content -LiteralPath $agentPidPath -Raw).Trim())"
    }
}

function Clear-ActiveEnvironment {
    $repoVaults = @(Get-RepoVaultFiles)
    $loadedState = Get-LoadedState
    $environment = if ($null -ne $loadedState) { [string]$loadedState.environment } else { $null }
    $environmentDir = if ($null -ne $environment) { Get-EnvironmentDir $environment } else { $null }

    if ($repoVaults.Count -gt 0) {
        Remove-RepoVaults
    }

    Stop-Agent
    Remove-Item -LiteralPath $vaultPasswordPath -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $publishedStatePath -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $statePath -Force -ErrorAction SilentlyContinue
    Remove-LoadedState

    return [pscustomobject]@{
        Environment       = $environment
        EnvironmentDir    = $environmentDir
        RemovedVaultCount = $repoVaults.Count
    }
}

function Invoke-Save {
    Assert-Host

    $loadedState = Get-LoadedState
    if ($null -eq $loadedState) {
        throw "No loaded environment to save. Run 'pwsh Set-Environment.ps1 -Environment <name>' first."
    }

    $environment = [string]$loadedState.environment
    $environmentDir = Get-EnvironmentDir $environment
    if (-not (Test-Path -LiteralPath $environmentDir)) {
        throw "Loaded environment '$environment' directory is missing: $environmentDir"
    }

    Copy-RepoVaultsToEnvironment $environmentDir
    $savedVaultCount = @(Get-EnvironmentVaultFiles $environmentDir).Count
    $managedVaults = @(Get-RepoVaultFiles | ForEach-Object { Get-RelativePath $repoRoot $_.FullName })
    Set-LoadedState $environment $managedVaults ([string]$loadedState.loadedAt)

    Write-Host "Saved $savedVaultCount vault file(s) from the repository to $environmentDir."
    $activeState = Get-ActiveState
    if (Test-ActiveRuntime $activeState) {
        Write-Host "Environment '$environment' remains active."
    }
    else {
        Write-Host "Runtime for '$environment' is not active in this boot. Run 'pwsh Set-Environment.ps1 -Environment $environment' to reactivate it."
    }
}

function Invoke-Clear {
    Assert-Host
    Initialize-RuntimeDir

    $loadedState = Get-LoadedState
    $repoVaults = @(Get-RepoVaultFiles)
    Assert-NoOrphanedRepository $loadedState $repoVaults

    if ($null -ne $loadedState) {
        $environment = [string]$loadedState.environment
        $environmentDir = Get-EnvironmentDir $environment
        if (-not (Test-Path -LiteralPath $environmentDir)) {
            throw "Loaded environment '$environment' directory is missing: $environmentDir"
        }

        $changes = Get-VaultChanges $environmentDir
        if ($changes.HasChanges -and -not $forceEnabled) {
            $details = Get-VaultChangesText $changes
            throw "Environment '$environment' has pending repository vault changes:`n$details`nRun 'pwsh Set-Environment.ps1 -Save' to save them first, or 'pwsh Set-Environment.ps1 -Clear -Force' to discard them."
        }
    }

    $result = Clear-ActiveEnvironment
    if ($null -ne $result.Environment) {
        Write-Host "Cleared environment '$($result.Environment)'."
        if ($result.RemovedVaultCount -gt 0) {
            if ($forceEnabled) {
                Write-Host "Discarded $($result.RemovedVaultCount) repository vault file(s) without saving them."
            }
            else {
                Write-Host "Removed $($result.RemovedVaultCount) repository vault file(s); they matched the environment store."
            }
        }
    }
    else {
        Write-Host "No loaded environment."
        if ($result.RemovedVaultCount -gt 0) {
            Write-Host "Discarded $($result.RemovedVaultCount) unmanaged repository vault file(s)."
        }
    }
}

function Invoke-Switch {
    Assert-Host

    $Environment = Resolve-EnvironmentName $Environment
    $envDir = Get-EnvironmentDir $Environment
    if (-not (Test-Path -LiteralPath $envDir)) {
        New-Environment $Environment
        Write-Host "Environment '$Environment' did not exist and was created. Add its key and vaults, then re-run the switch."
        return
    }

    $activeState = Get-ActiveState
    $loadedState = Get-LoadedState
    if ($null -ne $activeState -and $activeState.environment -eq $Environment -and (Test-ActiveRuntime $activeState)) {
        Write-Host "Environment '$Environment' is already active."
        return
    }

    # Validate the orphan precondition before prompting for target secrets,
    # so an unattributable repository fails immediately instead of after both prompts.
    Assert-NoOrphanedRepository $loadedState @(Get-RepoVaultFiles)

    Initialize-RuntimeDir
    $key = Get-EnvironmentKey $envDir
    $targetVaults = @(Get-EnvironmentVaultFiles $envDir)
    foreach ($vault in $targetVaults) {
        Assert-Encrypted $vault.FullName
    }

    # Read the target secrets before changing anything, so a cancelled prompt
    # leaves the current environment active.
    $targetVaultPassword = $null
    if ($targetVaults.Count -gt 0) {
        $targetVaultPassword = Read-VaultPassword $Environment -RememberMe:$RememberMe
    }
    $sshPassphraseInfo = Get-EnvironmentSshPassphrase $Environment $key.PrivateKey

    # Save the current repository vaults to their loaded environment by default,
    # then clear the runtime before loading the target.
    if ($null -ne $loadedState) {
        $currentEnvironment = [string]$loadedState.environment
        $currentEnvironmentDir = Get-EnvironmentDir $currentEnvironment
        if (-not (Test-Path -LiteralPath $currentEnvironmentDir)) {
            throw "Loaded environment '$currentEnvironment' directory is missing: $currentEnvironmentDir"
        }
        Copy-RepoVaultsToEnvironment $currentEnvironmentDir
    }

    $null = Clear-ActiveEnvironment

    $managedVaults = @(Copy-EnvironmentVaultsToRepo $envDir)
    # Record the target as loaded as soon as its vaults are in the repository, so
    # a failure while starting the agent still leaves the vaults attributable.
    Set-LoadedState $Environment $managedVaults
    if ($managedVaults.Count -gt 0) {
        Write-ActiveVaultPassword $targetVaultPassword
    }
    else {
        Remove-Item -LiteralPath $vaultPasswordPath -Force -ErrorAction SilentlyContinue
    }

    try {
        $fingerprint = Start-Agent `
            -PrivateKeyPath $key.PrivateKey `
            -PublicKeyPath $key.PublicKey `
            -Passphrase $sshPassphraseInfo.Value `
            -PassphraseCacheVariable $sshPassphraseInfo.VariableName `
            -PassphraseFromCache:$sshPassphraseInfo.FromCache `
            -RememberPassphrase:$RememberMe
    }
    catch {
        if (-not $sshPassphraseInfo.FromCache) {
            throw
        }

        Clear-RememberedSecret $Environment "ssh"
        Write-Warning "The remembered SSH key passphrase for '$Environment' was rejected. Enter it again."
        $sshPassphraseInfo = Get-EnvironmentSshPassphrase $Environment $key.PrivateKey -ForcePrompt
        $fingerprint = Start-Agent `
            -PrivateKeyPath $key.PrivateKey `
            -PublicKeyPath $key.PublicKey `
            -Passphrase $sshPassphraseInfo.Value `
            -PassphraseCacheVariable $sshPassphraseInfo.VariableName `
            -RememberPassphrase:$RememberMe
    }

    $publicKey = (Get-Content -LiteralPath $key.PublicKey -Raw).Trim()

    $state = [ordered]@{
        environment        = $Environment
        generation         = [guid]::NewGuid().ToString("N")
        updatedAt          = (Get-Date).ToUniversalTime().ToString("o")
        vaultPasswordFile  = if ($managedVaults.Count -gt 0) { $containerVaultPasswordPath } else { $null }
        hostVaultPasswordFile = if ($managedVaults.Count -gt 0) { $vaultPasswordPath } else { $null }
        sshAgentSocket     = $containerAgentSocketPath
        hostSshAgentSocket = $agentSocketPath
        sshPublicKey       = $publicKey
        managedVaults      = @($managedVaults)
    }
    Write-JsonFile $statePath $state
    Write-JsonFile $publishedStatePath $state

    Write-Host "Active environment: $Environment"
    Write-Host "Vaults: $(@($managedVaults).Count)"
    Write-Host "SSH key fingerprint: $fingerprint"
    Write-Host "Runtime directory: $RuntimeRoot"
}


function ConvertFrom-SecureStringPlain([System.Security.SecureString]$SecureString) {
    return [pscredential]::new("dummy", $SecureString).GetNetworkCredential().Password
}

function Get-SecretCacheVariableName([string]$Environment, [string]$Kind) {
    $key = "$Environment`:$Kind"
    $sha256 = [System.Security.Cryptography.SHA256]::Create()
    try {
        $bytes = $sha256.ComputeHash([System.Text.Encoding]::UTF8.GetBytes($key))
    }
    finally {
        $sha256.Dispose()
    }

    $hash = [Convert]::ToHexString($bytes).ToUpperInvariant()
    return "HOMELAB_KEY_$($hash.Substring(0, 16))"
}

function Get-RememberedSecret([string]$Environment, [string]$Kind) {
    $variableName = Get-SecretCacheVariableName $Environment $Kind
    $serialized = [Environment]::GetEnvironmentVariable($variableName)
    if ([string]::IsNullOrEmpty($serialized)) {
        return $null
    }

    try {
        $secure = ConvertTo-SecureString $serialized
        return ConvertFrom-SecureStringPlain $secure
    }
    catch {
        Write-Warning "Could not read cached $Kind secret for '$Environment': $_"
        Clear-RememberedSecret $Environment $Kind
        return $null
    }
}

function Set-RememberedSecret([string]$Environment, [string]$Kind, [string]$Value) {
    if ([string]::IsNullOrEmpty($Value)) {
        return $false
    }

    try {
        $variableName = Get-SecretCacheVariableName $Environment $Kind
        $serialized = ConvertFrom-SecureString (
            ConvertTo-SecureString -String $Value -AsPlainText -Force
        )
        [Environment]::SetEnvironmentVariable($variableName, $serialized, "Process")
        return $true
    }
    catch {
        Write-Warning "Could not cache $Kind secret for '$Environment': $_"
        return $false
    }
}

function Clear-RememberedSecret([string]$Environment, [string]$Kind) {
    $variableName = Get-SecretCacheVariableName $Environment $Kind
    Remove-Item -Path "Env:$variableName" -ErrorAction SilentlyContinue
}

function Test-PrivateKeyEncrypted([string]$PrivateKeyPath) {
    if (-not (Get-Command "ssh-keygen" -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: 'ssh-keygen' not found on PATH."
    }

    $null = & ssh-keygen -y -P "" -f $PrivateKeyPath 2>&1
    return $LASTEXITCODE -ne 0
}

function Ensure-SshAskPass([string]$CacheVariableName) {
    if ($CacheVariableName -notmatch "^HOMELAB_KEY_[0-9A-F]{16}$") {
        throw "Invalid SSH askpass cache variable name '$CacheVariableName'."
    }

    $askPassDirectory = Split-Path -Parent $sshAskPassPath
    New-Item -ItemType Directory -Force -Path $askPassDirectory | Out-Null
    if ($IsLinux -or $IsMacOS) {
        & chmod 700 $askPassDirectory
        if ($LASTEXITCODE -ne 0) {
            throw "Could not set permissions on '$askPassDirectory'."
        }
    }

    $scriptContent = "#!/bin/sh`nexec pwsh -NoLogo -NoProfile -NonInteractive -Command '[pscredential]::new(`"dummy`", (`$env:$CacheVariableName | ConvertTo-SecureString)).GetNetworkCredential().Password'`n"
    $existingContent = if (Test-Path -LiteralPath $sshAskPassPath) {
        Get-Content -LiteralPath $sshAskPassPath -Raw
    }
    else {
        ""
    }

    if ($existingContent -ne $scriptContent) {
        [System.IO.File]::WriteAllText($sshAskPassPath, $scriptContent, [System.Text.UTF8Encoding]::new($false))
        if ($IsLinux -or $IsMacOS) {
            & chmod 700 $sshAskPassPath
            if ($LASTEXITCODE -ne 0) {
                throw "Could not set permissions on '$sshAskPassPath'."
            }
        }
    }

    return $sshAskPassPath
}

function Restore-EnvironmentVariable([string]$Name, $Value) {
    if ($null -eq $Value) {
        Remove-Item -Path "Env:$Name" -ErrorAction SilentlyContinue
    }
    else {
        Set-Item -Path "Env:$Name" -Value $Value
    }
}

function Invoke-SshAdd([string]$PrivateKeyPath, [string]$Passphrase, [string]$CacheVariableName, [bool]$KeepOnSuccess) {
    if ([string]::IsNullOrEmpty($Passphrase)) {
        & ssh-add $PrivateKeyPath
        return $LASTEXITCODE
    }

    $askPass = Ensure-SshAskPass $CacheVariableName
    $previousAskPass = $env:SSH_ASKPASS
    $previousAskPassRequire = $env:SSH_ASKPASS_REQUIRE
    $serialized = ConvertFrom-SecureString (
        ConvertTo-SecureString -String $Passphrase -AsPlainText -Force
    )
    [Environment]::SetEnvironmentVariable($CacheVariableName, $serialized, "Process")

    $exitCode = 1
    try {
        $env:SSH_ASKPASS = $askPass
        $env:SSH_ASKPASS_REQUIRE = "force"
        & ssh-add $PrivateKeyPath
        $exitCode = $LASTEXITCODE
        return $exitCode
    }
    finally {
        Restore-EnvironmentVariable "SSH_ASKPASS" $previousAskPass
        Restore-EnvironmentVariable "SSH_ASKPASS_REQUIRE" $previousAskPassRequire
        if ($exitCode -ne 0 -or -not $KeepOnSuccess) {
            Remove-Item -Path "Env:$CacheVariableName" -ErrorAction SilentlyContinue
        }
    }
}

function Get-EnvironmentSshPassphrase([string]$Environment, [string]$PrivateKeyPath, [switch]$ForcePrompt) {
    if (-not (Test-PrivateKeyEncrypted $PrivateKeyPath)) {
        return [pscustomobject]@{
            Value        = $null
            VariableName = $null
            FromCache    = $false
            Prompted     = $false
        }
    }

    $variableName = Get-SecretCacheVariableName $Environment "ssh"
    if (-not $ForcePrompt) {
        $rememberedPassphrase = Get-RememberedSecret $Environment "ssh"
        if ($null -ne $rememberedPassphrase) {
            return [pscustomobject]@{
                Value        = $rememberedPassphrase
                VariableName = $variableName
                FromCache    = $true
                Prompted     = $false
            }
        }
    }

    $securePassphrase = Read-Host -Prompt "SSH key passphrase for '$Environment'?" -AsSecureString
    $plainPassphrase = ConvertFrom-SecureStringPlain $securePassphrase
    if ([string]::IsNullOrWhiteSpace($plainPassphrase)) {
        throw "No SSH key passphrase supplied."
    }

    return [pscustomobject]@{
        Value        = $plainPassphrase
        VariableName = $variableName
        FromCache    = $false
        Prompted     = $true
    }
}


Main
