#!/usr/bin/env pwsh
#Requires -Version 7

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$inventory = Join-Path $repoRoot "inventory/hosts.yml"
$playbook = Join-Path $repoRoot "playbooks/add-public-gateway.yml"

function Assert-Path([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) {
        throw "Missing path: $Path"
    }

    Write-Host "[ok] $Path"
}

function Assert-Command([string]$Name) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "Missing dependency: '$Name' not found on PATH."
    }

    Write-Host "[ok] $Name"
}

function Get-InventoryGroupHostNames($Group) {
    if ($null -eq $Group -or $null -eq $Group.hosts) {
        return @()
    }

    # ansible-inventory has emitted both an object keyed by host name and a
    # plain list of host names across ansible-core versions.
    if ($Group.hosts -is [System.Management.Automation.PSCustomObject]) {
        return @($Group.hosts.PSObject.Properties.Name)
    }

    return @($Group.hosts)
}

function Get-AllowedIpCidrs([string]$Config) {
    $cidrs = @()
    foreach ($line in ($Config -split "\r?\n")) {
        if ($line -match '^\s*AllowedIPs\s*=\s*(.+)$') {
            $cidrs += $Matches[1].Split(',') | ForEach-Object { $_.Trim() } | Where-Object { $_ }
        }
    }

    return $cidrs
}

function Test-IPv4InCidr([string]$Address, [string]$Cidr) {
    $parts = $Cidr.Split('/')
    $prefix = if ($parts.Count -gt 1) { [int]$parts[1] } else { 32 }

    try {
        $addressBytes = ([System.Net.IPAddress]::Parse($Address)).GetAddressBytes()
        $networkBytes = ([System.Net.IPAddress]::Parse($parts[0])).GetAddressBytes()
    }
    catch {
        return $false
    }

    if ($addressBytes.Length -ne 4 -or $networkBytes.Length -ne 4) {
        return $false
    }

    for ($index = 0; $index -lt 4; $index++) {
        $bitsInByte = [Math]::Min(8, [Math]::Max(0, $prefix - ($index * 8)))
        if ($bitsInByte -eq 0) {
            break
        }

        $mask = (0xFF -shl (8 - $bitsInByte)) -band 0xFF
        if (($addressBytes[$index] -band $mask) -ne ($networkBytes[$index] -band $mask)) {
            return $false
        }
    }

    return $true
}

Assert-Command "ansible-inventory"
Assert-Command "ansible-playbook"
Assert-Command "ansible-lint"

$activeVaultPasswordPath = Join-Path $HOME ".homelab-active/vault_pass"
if (-not (Test-Path -LiteralPath $activeVaultPasswordPath)) {
    throw "No active environment. Run Set-Environment.ps1 on the container host."
}
$env:ANSIBLE_VAULT_PASSWORD_FILE = $activeVaultPasswordPath

Assert-Path $playbook
Assert-Path $inventory

foreach ($role in @("add_caddy", "add_firewall", "add_vpn_gateway", "add_website", "add_monitoring", "add_vpn_client")) {
    Assert-Path (Join-Path $repoRoot "playbooks/roles/$role/tasks/main.yml")
}

if (Test-Path -LiteralPath (Join-Path $repoRoot "playbooks/roles/add_lobby")) {
    throw "add_lobby must be removed; lobby is a published public website."
}
Write-Host "[ok] legacy add_lobby role is removed"

$backupReadmeTemplate = Join-Path $repoRoot "playbooks/roles/add_website/templates/website-backup-README.md.j2"
Assert-Path (Join-Path $repoRoot "playbooks/roles/add_monitoring/templates/monitoring-snapshot.sh.j2")
Assert-Path (Join-Path $repoRoot "playbooks/roles/add_monitoring/templates/monitoring-restore.sh.j2")
Assert-Path (Join-Path $repoRoot "playbooks/roles/add_vpn_gateway/templates/vpn-gateway-backup.sh.j2")
Assert-Path (Join-Path $repoRoot "playbooks/roles/add_vpn_gateway/templates/vpn-gateway-restore.sh.j2")
Assert-Path (Join-Path $repoRoot "playbooks/roles/add_monitoring/templates/app.env.j2")
Assert-Path (Join-Path $repoRoot "playbooks/roles/add_monitoring/templates/app.Dockerfile.j2")
foreach ($template in @(
        "website-schema.json",
        "website-policy.json.j2",
        "website-validate.py.j2",
        "website-deploy.sh.j2",
        "website-deploy.cron.j2",
        "website-deploy.logrotate.j2",
        "website-publish-README.md.j2",
        "website-backup-README.md.j2"
    )) {
    Assert-Path (Join-Path $repoRoot "playbooks/roles/add_website/templates/$template")
}

$backupReadmeContent = Get-Content -LiteralPath $backupReadmeTemplate -Raw
foreach ($requiredText in @(
        "0640",
        "rsync",
        "rrsync",
        "add_website_data_root"
    )) {
    if ($backupReadmeContent -notmatch ([regex]::Escape($requiredText))) {
        throw "Backup README template is missing: $requiredText"
    }
}
Write-Host "[ok] backup readme covers location, permissions, and rsync"

$inventoryJson = & ansible-inventory -i $inventory --list | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) {
    throw "ansible-inventory failed for $inventory."
}

$vpnGatewayHosts = @(Get-InventoryGroupHostNames $inventoryJson.vpn_gateway)
$websiteHosts = @(Get-InventoryGroupHostNames $inventoryJson.website)
$monitoringHosts = @(Get-InventoryGroupHostNames $inventoryJson.monitoring)

# Co-hosting is allowed: a host may be in both groups. Do not assert they are
# disjoint, and keep the union as the set of public/Caddy hosts.
$vserverHostNames = @(($vpnGatewayHosts + $websiteHosts) | Select-Object -Unique)
if ($vserverHostNames.Count -eq 0) {
    throw "No hosts found in the vpn_gateway or website inventory groups."
}

$unexpectedMonitoringHosts = @($monitoringHosts | Where-Object { $vserverHostNames -notcontains $_ })
if ($unexpectedMonitoringHosts.Count -gt 0) {
    throw "Monitoring hosts must also be public gateway hosts: $($unexpectedMonitoringHosts -join ', ')"
}
Write-Host "[ok] monitoring hosts are public gateway hosts"

# Proxmox hosts (n2/n5) must never be reachable from a gateway, directly or
# over VPN. This is a warning rather than a hard failure so inventory details
# can still be verified while the misconfiguration is being fixed.
$proxmoxHosts = @(Get-InventoryGroupHostNames $inventoryJson.proxmox)
$proxmoxAddresses = @()
foreach ($proxmoxHost in $proxmoxHosts) {
    $proxmoxHostJson = & ansible-inventory -i $inventory --host $proxmoxHost | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0) {
        throw "ansible-inventory --host failed for $proxmoxHost."
    }

    if ($proxmoxHostJson.PSObject.Properties.Name -contains 'network') {
        foreach ($suffix in @($proxmoxHostJson.network.PSObject.Properties.Name)) {
            $address = [string]$proxmoxHostJson.network.$suffix
            if ([string]::IsNullOrWhiteSpace($address)) {
                continue
            }

            $proxmoxAddresses += [pscustomobject]@{
                Host = $proxmoxHost
                Address = $address
            }

            if ($suffix -match '(^|\.)vpn\.lan$' -or $address -match '^10\.13\.') {
                Write-Warning "Proxmox host '$proxmoxHost' declares network '$suffix' ($address). Proxmox hosts must never be reachable from the gateway, including over VPN."
            }
        }
    }

    if ($proxmoxHostJson.PSObject.Properties.Name -contains 'dns_aliases') {
        foreach ($alias in @($proxmoxHostJson.dns_aliases)) {
            if ([string]$alias -match '\.vpn\.lan$') {
                Write-Warning "Proxmox host '$proxmoxHost' declares VPN DNS alias '$alias'. Proxmox hosts must never be reachable from the gateway, including over VPN."
            }
        }
    }
}

foreach ($hostName in $vserverHostNames) {
    $hostVarsJson = & ansible-inventory -i $inventory --host $hostName | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0) {
        throw "ansible-inventory --host failed for $hostName."
    }

    if (-not ($hostVarsJson.PSObject.Properties.Name -contains 'add_vpn_client_config')) {
        continue
    }

    $vpnConfig = [string]$hostVarsJson.add_vpn_client_config
    foreach ($cidr in @(Get-AllowedIpCidrs -Config $vpnConfig)) {
        foreach ($proxmoxAddress in $proxmoxAddresses) {
            if (Test-IPv4InCidr -Address $proxmoxAddress.Address -Cidr $cidr) {
                Write-Warning "Gateway '$hostName' VPN AllowedIPs '$cidr' includes Proxmox host '$($proxmoxAddress.Host)' ($($proxmoxAddress.Address)). Proxmox hosts must never be reachable from the gateway, including over VPN."
            }
        }
    }
}

$allRouteHostnames = @()

foreach ($hostName in $vserverHostNames) {
    $inGateway = $vpnGatewayHosts -contains $hostName
    $inWebsite = $websiteHosts -contains $hostName

    Write-Host "[ok] vserver inventory host: $hostName"

    $hostVarsPath = Join-Path $repoRoot "inventory/host_vars/$hostName/host.yml"
    Assert-Path $hostVarsPath

    $hostVarsContent = Get-Content -LiteralPath $hostVarsPath -Raw

    $placeholderPattern = 'example\.com|vpn\.example\.com|admin@example\.com'
    if ($hostVarsContent -match $placeholderPattern) {
        throw "Replace the example domains in $hostVarsPath before running the playbook."
    }

    $forbiddenKeys = @(
        "vmid",
        "proxmox_node",
        "proxmox_iso_filename",
        "host_users",
        "extra_disks"
    )

    foreach ($key in $forbiddenKeys) {
        if ($hostVarsContent -match "(?m)^\s*$([regex]::Escape($key))\s*:") {
            throw "Public gateway host vars must not contain '$key'."
        }
    }

    $hostVarsJson = & ansible-inventory -i $inventory --host $hostName | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0) {
        throw "ansible-inventory --host failed for $hostName."
    }

    foreach ($key in @("add_firewall_allowed_tcp_ports", "add_firewall_allowed_udp_ports")) {
        if ($hostVarsContent -notmatch "(?m)^\s*$([regex]::Escape($key))\s*:") {
            throw "Missing host firewall var on $hostName`: $key"
        }
    }

    $tcpPorts = @($hostVarsJson.add_firewall_allowed_tcp_ports)
    if ($tcpPorts -notcontains 80 -or $tcpPorts -notcontains 443) {
        throw "$hostName must allow TCP 80 and 443."
    }

    $udpPorts = @($hostVarsJson.add_firewall_allowed_udp_ports)
    if ($udpPorts -notcontains 443) {
        throw "$hostName must allow UDP 443 for Caddy HTTP/3."
    }

    Write-Host "[ok] $hostName host firewall exposure"

    # Every public host terminates TLS through add_caddy.
    if ($hostVarsContent -notmatch "(?m)^\s*add_caddy_acme_email\s*:") {
        throw "Missing required host var on $hostName`: add_caddy_acme_email"
    }
    if ($hostVarsContent -notmatch "(?m)^\s*add_caddy_routes\s*:") {
        throw "Missing required host var on $hostName`: add_caddy_routes"
    }

    # Static routes may be empty: website routes are registered dynamically.
    $routes = @($hostVarsJson.add_caddy_routes)
    foreach ($route in $routes) {
        $hostnames = @($route.hostnames)
        if ($hostnames.Count -eq 0) {
            throw "A caddy route on $hostName is missing hostnames."
        }
        if ([string]::IsNullOrWhiteSpace($route.upstream)) {
            throw "A caddy route on $hostName is missing an upstream."
        }
        $allRouteHostnames += $hostnames
    }

    Write-Host "[ok] $hostName caddy routes"

    if ($inGateway) {
        if ($hostVarsContent -notmatch '(?m)^# vault\.yml:\s*$') {
            throw "Missing '# vault.yml:' template marker in $hostVarsPath"
        }
        if ($hostVarsContent -notmatch 'add_vpn_gateway_wg_easy_init_password') {
            throw "Missing add_vpn_gateway_wg_easy_init_password vault template entry"
        }
        if ($hostVarsContent -notmatch "(?m)^\s*add_firewall_wireguard_ports\s*:") {
            throw "Missing host firewall var on $hostName`: add_firewall_wireguard_ports"
        }

        $wireguardPorts = @($hostVarsJson.add_firewall_wireguard_ports)
        if ($wireguardPorts -notcontains 51820) {
            throw "$hostName must allow UDP 51820 for WireGuard."
        }

        Write-Host "[ok] $hostName VPN vault marker and WireGuard port"
    }

    if ($inWebsite) {
        $removedWebsiteKeys = @(
            "add_website_domain",
            "add_website_image",
            "add_website_container_name",
            "add_website_content_dir",
            "add_website_publish_bind",
            "add_website_publish_port",
            "add_website_join_proxy_network",
            "add_website_pull_images",
            "add_website_placeholder_enabled",
            "add_website_services",
            "add_lobby_domain"
        )

        foreach ($key in $removedWebsiteKeys) {
            if ($hostVarsContent -match "(?m)^\s*$([regex]::Escape($key))\s*:") {
                throw "Removed website scalar '$key' is still set on $hostName."
            }
        }

        foreach ($key in @(
                "add_website_domain_suffixes",
                "add_website_reserved_domains"
            )) {
            if ($hostVarsContent -notmatch "(?m)^\s*$([regex]::Escape($key))\s*:") {
                throw "Missing website policy on $hostName`: $key"
            }
        }

        $reservedDomains = @($hostVarsJson.add_website_reserved_domains)
        if ($reservedDomains -notcontains "vpn.co3d.eu") {
            throw "$hostName must reserve vpn.co3d.eu from website registration."
        }
        if ($reservedDomains -notcontains "status.co3d.eu") {
            throw "$hostName must reserve status.co3d.eu from website registration."
        }

        Write-Host "[ok] $hostName website policy"
    }

    $removedGatewayKeys = @(
        "add_vpn_gateway_acme_email",
        "add_vpn_gateway_routes",
        "add_vpn_gateway_caddy_"
    )

    foreach ($key in $removedGatewayKeys) {
        if ($hostVarsContent -match "(?m)^\s*$([regex]::Escape($key))") {
            throw "Removed gateway scalar '$key' is still set on $hostName."
        }
    }
}

$duplicateRouteHostnames = @(
    $allRouteHostnames
    | Group-Object
    | Where-Object { $_.Count -gt 1 }
    | ForEach-Object { $_.Name }
)

if ($duplicateRouteHostnames.Count -gt 0) {
    Write-Warning "Caddy route hostnames are declared on more than one host: $($duplicateRouteHostnames -join ', '). DNS now decides which host receives traffic."
}

Write-Host "[ok] caddy routes and website policy are valid"

$playbookContent = Get-Content -LiteralPath $playbook -Raw
if ($playbookContent -match 'add_proxmox_vm|export_autoinstall_seed|proxmox_api') {
    throw "add-public-gateway.yml must not depend on the Proxmox/PXE workflow."
}
if ($playbookContent -notmatch "groups\['monitoring'\]" -or $playbookContent -notmatch "role: add_monitoring") {
    throw "add-public-gateway.yml must wire add_monitoring through the monitoring group."
}
if ($playbookContent -notmatch "role: add_vpn_client") {
    throw "add-public-gateway.yml must wire add_vpn_client for monitoring hosts."
}
Write-Host "[ok] playbook is standalone and monitoring is wired"

$monitoringDefaultsPath = Join-Path $repoRoot "playbooks/roles/add_monitoring/defaults/main.yml"
$monitoringDefaults = Get-Content -LiteralPath $monitoringDefaultsPath -Raw
if ($monitoringDefaults -notmatch '@sha256:') {
    throw "The monitoring image must be digest-pinned."
}
if ($monitoringDefaults -notmatch '(?m)^add_monitoring_kuma_listen_host:\s*127\.0\.0\.1\s*$') {
    throw "The monitoring admin UI must stay loopback-only."
}
if ($monitoringDefaults -notmatch '(?m)^add_monitoring_snapshot_script_path:\s*/usr/local/sbin/monitoring-snapshot\s*$') {
    throw "The monitoring snapshot script path must be stable for restic."
}
if ($monitoringDefaults -notmatch '(?m)^add_monitoring_smtp:\s*\{\}\s*$') {
    throw "Monitoring SMTP config must be optional by default."
}
if ($monitoringDefaults -notmatch '(?m)^add_monitoring_app_listen_host:\s*127\.0\.0\.1\s*$') {
    throw "The rackview listener must stay loopback-only."
}
Write-Host "[ok] monitoring image pin, loopback listeners, snapshot hook, and optional SMTP config"

$vpnGatewayDefaultsPath = Join-Path $repoRoot "playbooks/roles/add_vpn_gateway/defaults/main.yml"
$vpnGatewayDefaults = Get-Content -LiteralPath $vpnGatewayDefaultsPath -Raw
if ($vpnGatewayDefaults -notmatch '(?m)^add_vpn_gateway_backup_script_path:\s*/usr/local/sbin/vpn-gateway-backup\s*$') {
    throw "The vpn_gateway backup script path must be stable for restic."
}
Write-Host "[ok] vpn_gateway backup hook"

& ansible-playbook -i $inventory $playbook --syntax-check | Out-Null
if ($LASTEXITCODE -ne 0) {
    throw "add-public-gateway.yml syntax check failed."
}
Write-Host "[ok] playbook syntax"

$lintTargets = @(
    $playbook,
    (Join-Path $repoRoot "playbooks/roles/add_caddy"),
    (Join-Path $repoRoot "playbooks/roles/add_firewall"),
    (Join-Path $repoRoot "playbooks/roles/add_vpn_gateway"),
    (Join-Path $repoRoot "playbooks/roles/add_website"),
    (Join-Path $repoRoot "playbooks/roles/add_monitoring"),
    (Join-Path $repoRoot "playbooks/roles/add_vpn_client"),
    (Join-Path $repoRoot "playbooks/roles/add_docker")
)

& ansible-lint @lintTargets
if ($LASTEXITCODE -ne 0) {
    throw "ansible-lint failed for the public gateway playbook and roles."
}
Write-Host "[ok] ansible-lint"

Write-Host "public gateway configuration verification passed"
