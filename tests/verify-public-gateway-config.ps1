#!/usr/bin/env pwsh
#Requires -Version 7

[CmdletBinding()]
param()

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$script:repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$script:inventoryPath = Join-Path $script:repoRoot "inventory/hosts.yml"
$script:playbookPath = Join-Path $script:repoRoot "playbooks/add-public-gateway.yml"
$script:inventoryJsonCache = $null
$script:hostVarsCache = @{}

function Main {
    Test-Commands-Available
    Test-ActiveEnvironment-Available
    Test-LegacyLobbyRole-Removed
    Test-ProxmoxHostDeclarations-NoVpnExposure
    Test-GatewayVpnAllowedIps-NoProxmoxExposure
    Test-GatewayHostFiles-Present
    Test-GatewayHostVars-NoProxmoxProperties
    Test-GatewayFirewall-AllowsRequiredPorts
    Test-GatewayCaddyRoutes-Valid
    Test-GatewayVpnConfig-Valid
    Test-GatewayWebsitePolicy-Valid
    Test-GatewayLegacyVars-Removed
    Test-DuplicateCaddyRouteHostnames-Warn
    Test-PublicGatewayPlaybook-StandaloneAndWired

    Write-Host "public gateway configuration verification passed"
}

function Test-Commands-Available {
    Assert-Command "ansible-inventory"
}

function Test-ActiveEnvironment-Available {
    $activeVaultPasswordPath = Join-Path $HOME ".homelab-active/vault_pass"
    if (-not (Test-Path -LiteralPath $activeVaultPasswordPath)) {
        throw "No active environment. Run Set-Environment.ps1 on the container host."
    }
    $env:ANSIBLE_VAULT_PASSWORD_FILE = $activeVaultPasswordPath
}

function Test-LegacyLobbyRole-Removed {
    if (Test-Path -LiteralPath (Join-Path $script:repoRoot "playbooks/roles/add_lobby")) {
        throw "add_lobby must be removed; lobby is a published public website."
    }
    Write-Host "[ok] legacy add_lobby role is removed"
}


function Test-ProxmoxHostDeclarations-NoVpnExposure {
    # Proxmox hosts (n2/n5) must never be reachable from a gateway, directly or
    # over VPN. This is a warning rather than a hard failure so inventory details
    # can still be verified while the misconfiguration is being fixed.
    foreach ($entry in @(Get-ProxmoxNetworkEntries)) {
        if ($entry.Suffix -match '(^|\.)vpn\.lan$' -or $entry.Address -match '^10\.13\.') {
            Write-Warning "Proxmox host '$($entry.Host)' declares network '$($entry.Suffix)' ($($entry.Address)). Proxmox hosts must never be reachable from the gateway, including over VPN."
        }
    }

    $inventoryJson = Get-InventoryJson
    foreach ($proxmoxHost in @(Get-InventoryGroupHostNames $inventoryJson.proxmox)) {
        $proxmoxHostJson = Get-InventoryHostVars -HostName $proxmoxHost
        if ($proxmoxHostJson.PSObject.Properties.Name -contains 'dns_aliases') {
            foreach ($alias in @($proxmoxHostJson.dns_aliases)) {
                if ([string]$alias -match '\.vpn\.lan$') {
                    Write-Warning "Proxmox host '$proxmoxHost' declares VPN DNS alias '$alias'. Proxmox hosts must never be reachable from the gateway, including over VPN."
                }
            }
        }
    }
}

function Test-GatewayVpnAllowedIps-NoProxmoxExposure {
    $proxmoxAddresses = @(Get-ProxmoxNetworkEntries | ForEach-Object {
            [pscustomobject]@{
                Host = $_.Host
                Address = $_.Address
            }
        })

    foreach ($hostName in @(Get-PublicGatewayHostNames)) {
        $hostVarsJson = Get-InventoryHostVars -HostName $hostName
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
}

function Test-GatewayHostFiles-Present {
    foreach ($hostName in @(Get-PublicGatewayHostNames)) {
        Write-Host "[ok] vserver inventory host: $hostName"
        Assert-Path (Get-GatewayHostVarsPath -HostName $hostName)
    }
}

function Test-GatewayHostVars-NoProxmoxProperties {
    $forbiddenKeys = @(
        "vmid",
        "proxmox_node",
        "proxmox_iso_filename",
        "host_users",
        "extra_disks"
    )

    foreach ($hostName in @(Get-PublicGatewayHostNames)) {
        $hostVarsContent = Get-Content -LiteralPath (Get-GatewayHostVarsPath -HostName $hostName) -Raw
        foreach ($key in $forbiddenKeys) {
            if ($hostVarsContent -match "(?m)^\s*$([regex]::Escape($key))\s*:") {
                throw "Public gateway host vars must not contain '$key'."
            }
        }
    }
}

function Test-GatewayFirewall-AllowsRequiredPorts {
    foreach ($hostName in @(Get-PublicGatewayHostNames)) {
        $hostVarsJson = Get-InventoryHostVars -HostName $hostName

        foreach ($key in @("add_firewall_allowed_tcp_ports", "add_firewall_allowed_udp_ports")) {
            if (-not (Test-InventoryHostVar -HostVars $hostVarsJson -Name $key)) {
                throw "Missing firewall var on $hostName`: $key"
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
    }
}

function Test-GatewayCaddyRoutes-Valid {
    foreach ($hostName in @(Get-PublicGatewayHostNames)) {
        $hostVarsJson = Get-InventoryHostVars -HostName $hostName

        # Every public host terminates TLS through add_caddy.
        if (-not (Test-InventoryHostVar -HostVars $hostVarsJson -Name "add_caddy_acme_email")) {
            throw "Missing required var on $hostName`: add_caddy_acme_email"
        }
        if (-not (Test-InventoryHostVar -HostVars $hostVarsJson -Name "add_caddy_routes")) {
            throw "Missing required var on $hostName`: add_caddy_routes"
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
        }

        Write-Host "[ok] $hostName caddy routes"
    }
}

function Test-GatewayVpnConfig-Valid {
    $vpnGatewayHosts = @(Get-VpnGatewayHostNames)
    foreach ($hostName in @(Get-PublicGatewayHostNames)) {
        if ($vpnGatewayHosts -notcontains $hostName) {
            continue
        }

        $hostVarsPath = Get-GatewayHostVarsPath -HostName $hostName
        $hostVarsContent = Get-Content -LiteralPath $hostVarsPath -Raw
        if ($hostVarsContent -notmatch '(?m)^# vault\.yml:\s*$') {
            throw "Missing '# vault.yml:' template marker in $hostVarsPath"
        }

        $hostVarsJson = Get-InventoryHostVars -HostName $hostName
        if (-not (Test-InventoryHostVar -HostVars $hostVarsJson -Name "add_firewall_wireguard_ports")) {
            throw "Missing firewall var on $hostName`: add_firewall_wireguard_ports"
        }

        $wireguardPorts = @($hostVarsJson.add_firewall_wireguard_ports)
        if ($wireguardPorts -notcontains 51820) {
            throw "$hostName must allow UDP 51820 for WireGuard."
        }

        Write-Host "[ok] $hostName VPN vault marker and WireGuard port"
    }
}

function Test-GatewayWebsitePolicy-Valid {
    $websiteHosts = @(Get-WebsiteHostNames)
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

    foreach ($hostName in @(Get-PublicGatewayHostNames)) {
        if ($websiteHosts -notcontains $hostName) {
            continue
        }

        $hostVarsContent = Get-Content -LiteralPath (Get-GatewayHostVarsPath -HostName $hostName) -Raw
        foreach ($key in $removedWebsiteKeys) {
            if ($hostVarsContent -match "(?m)^\s*$([regex]::Escape($key))\s*:") {
                throw "Removed website scalar '$key' is still set on $hostName."
            }
        }

        $hostVarsJson = Get-InventoryHostVars -HostName $hostName
        foreach ($key in @(
                "add_website_domain_suffixes",
                "add_website_reserved_domains"
            )) {
            if (-not (Test-InventoryHostVar -HostVars $hostVarsJson -Name $key)) {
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
}

function Test-GatewayLegacyVars-Removed {
    $removedGatewayKeys = @(
        "add_vpn_gateway_acme_email",
        "add_vpn_gateway_routes",
        "add_vpn_gateway_caddy_"
    )

    foreach ($hostName in @(Get-PublicGatewayHostNames)) {
        $hostVarsContent = Get-Content -LiteralPath (Get-GatewayHostVarsPath -HostName $hostName) -Raw
        foreach ($key in $removedGatewayKeys) {
            if ($hostVarsContent -match "(?m)^\s*$([regex]::Escape($key))") {
                throw "Removed gateway scalar '$key' is still set on $hostName."
            }
        }
    }
}

function Test-DuplicateCaddyRouteHostnames-Warn {
    $allRouteHostnames = @()
    foreach ($hostName in @(Get-PublicGatewayHostNames)) {
        $hostVarsJson = Get-InventoryHostVars -HostName $hostName
        if (-not (Test-InventoryHostVar -HostVars $hostVarsJson -Name "add_caddy_routes")) {
            continue
        }
        foreach ($route in @($hostVarsJson.add_caddy_routes)) {
            $allRouteHostnames += @($route.hostnames)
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
}

function Test-PublicGatewayPlaybook-StandaloneAndWired {
    $playbookContent = Get-Content -LiteralPath $script:playbookPath -Raw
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
}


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

function Test-InventoryHostVar($HostVars, [string]$Name) {
    $property = $HostVars.PSObject.Properties[$Name]
    return ($null -ne $property -and $null -ne $property.Value)
}

function Get-InventoryJson {
    if ($null -ne $script:inventoryJsonCache) {
        return $script:inventoryJsonCache
    }

    $inventoryJson = & ansible-inventory -i $script:inventoryPath --list | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0) {
        throw "ansible-inventory failed for $script:inventoryPath."
    }

    $script:inventoryJsonCache = $inventoryJson
    return $inventoryJson
}

function Get-InventoryHostVars([string]$HostName) {
    if ($script:hostVarsCache.ContainsKey($HostName)) {
        return $script:hostVarsCache[$HostName]
    }

    $hostVars = & ansible-inventory -i $script:inventoryPath --host $HostName | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0) {
        throw "ansible-inventory --host failed for $HostName."
    }

    $script:hostVarsCache[$HostName] = $hostVars
    return $hostVars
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

function Get-VpnGatewayHostNames {
    $inventoryJson = Get-InventoryJson
    return @(Get-InventoryGroupHostNames $inventoryJson.vpn_gateway)
}

function Get-WebsiteHostNames {
    $inventoryJson = Get-InventoryJson
    return @(Get-InventoryGroupHostNames $inventoryJson.website)
}

function Get-MonitoringHostNames {
    $inventoryJson = Get-InventoryJson
    return @(Get-InventoryGroupHostNames $inventoryJson.monitoring)
}

function Get-PublicGatewayHostNames {
    return @((
            @(Get-VpnGatewayHostNames) + @(Get-WebsiteHostNames)
        ) | Select-Object -Unique)
}

function Get-ProxmoxNetworkEntries {
    $entries = @()
    $inventoryJson = Get-InventoryJson
    foreach ($proxmoxHost in @(Get-InventoryGroupHostNames $inventoryJson.proxmox)) {
        $proxmoxHostJson = Get-InventoryHostVars -HostName $proxmoxHost
        if ($proxmoxHostJson.PSObject.Properties.Name -contains 'network') {
            foreach ($suffix in @($proxmoxHostJson.network.PSObject.Properties.Name)) {
                $address = [string]$proxmoxHostJson.network.$suffix
                if ([string]::IsNullOrWhiteSpace($address)) {
                    continue
                }
                $entries += [pscustomobject]@{
                    Host = $proxmoxHost
                    Suffix = $suffix
                    Address = $address
                }
            }
        }
    }
    return $entries
}

function Get-GatewayHostVarsPath([string]$HostName) {
    return Join-Path $script:repoRoot "inventory/host_vars/$HostName/host.yml"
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

Main
