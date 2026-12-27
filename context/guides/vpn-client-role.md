# VPN Client Role

This guide covers the `add_vpn_client` role and the related VM rollout paths.

## Scope

The role installs a WireGuard client on Ubuntu VM hosts by:

- installing `wireguard-tools`
- rendering a vaulted client config into `/etc/wireguard/<interface>.conf`
- enabling and starting `wg-quick@<interface>`

It is intentionally host-side only. Generating the per-host client config on the
WireGuard gateway is still an external step.

## Vaulted Host Variable

Each host should store its full client config in the host vault:

```yaml
add_vpn_client_config: |
  [Interface]
  Address = 10.13.0.10/32
  PrivateKey = SECRET_VALUE_HERE

  [Peer]
  PublicKey = SECRET_VALUE_HERE
  AllowedIPs = 10.13.0.0/24
  Endpoint = vpn.example:51820
```

The repo intentionally keeps the whole config vaulted instead of splitting out
the private key.
After adding the vaulted host variable, run `build.ps1` so the matching
`# vault.yml:` template comment in the host file stays in sync.

Each host that publishes `.vpn.lan` DNS names should also define its non-secret
VPN overlay IPv4 on the host entry in `inventory/hosts.yml`:

```yaml
network:
  lan: 192.168.178.194
  vpn.lan: 10.13.0.10
```

This keeps `.vpn.lan` DNS generation independent from cross-host access to
vaulted content. The `add_vpn_client` role resolves
`add_vpn_client_overlay_ipv4` from `network['vpn.lan']` unless overridden, and
validates that the `Address` inside the vaulted config matches it.

## Rollout Paths

For existing VMs:

```powershell
pwsh run.ps1 add-vpn-client.yml
```

For network-day-2 updates, `playbooks/set-vm-network.yml` also reapplies the
WireGuard client config when the vaulted variable is present.

For newly provisioned VMs, `playbooks/add-vm.yml` installs the VPN client during
guest configuration when the vaulted variable is present.

## DNS Behavior

Host-level `.vpn.lan` names gathered from `dns_aliases` or Docker reverse proxy
bindings use `network['vpn.lan']`. Inventory-derived `.vpn.lan` names follow the
same rule. If a host advertises a `.vpn.lan` name without `network['vpn.lan']`,
`add_unbound` fails rather than publishing the LAN IP (`network.lan`) by
mistake.

The role keeps the host's LAN resolver. A `DNS =` line in the vaulted WireGuard
client config is removed from the rendered `/etc/wireguard/<interface>.conf`
unless the host sets:

```yaml
add_vpn_client_use_vpn_dns: true
```

This matters because `wg-quick` registers every `DNS =` entry with
`systemd-resolved` as a default-route resolver. If the VPN config points at
overlay addresses such as the netcontrollers (`10.13.0.9`, `10.13.0.10`) and
that overlay path is unhealthy, `.lan` lookups fail even though the LAN
resolver is configured correctly. Hosts on the home LAN should use the LAN
resolver; the VPN DNS entries are intended for road-warrior clients only.

## Handshake Watchdog

WireGuard periodically re-handshakes, but doesn't re-resolve the configured hostname.

To follow endpoint dns changes, The role installs `wg-client-watchdog.timer`.
It restarts `wg-quick@<interface>` when the newest peer handshake is too old.
This re-resolves the endpoint and reapplies the DNS hooks.

To make a stale handshake a reliable failure signal on idle tunnels, the role
requires the tunnel to be continually active, or `PersistentKeepalive` to be configured.
