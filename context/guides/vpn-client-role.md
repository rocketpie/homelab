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

Each host must store its full client config in the host vault:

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

The vaulted WireGuard config is copied into
`/etc/wireguard/<interface>.conf`.

Each host that publishes `.vpn.lan` DNS names should also define its non-secret
VPN overlay IPv4 on the host entry in `inventory/hosts.yml`:

```yaml
network:
  lan: 192.168.178.194
  vpn.lan: 10.13.0.10
```

This keeps `.vpn.lan` DNS generation independent from cross-host access to
vaulted content. (link to netcontroller play?) 
The `add_vpn_client` role validates that the `Address` inside the vaulted config matches it.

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

client-side, vpn configuration including `DNS =` will make `systemd-resolved` use these
addresses for dns resolution. If the VPN config points at overlay addresses 
like `10.13.0.9`, and the tunnel is unhealthy, DNS lookups fail even though 
the resolver is configured correctly. Hosts on the .lan network should use the LAN
resolver directly, not via vpn.
The VPN DNS entries are intended for road-warrior clients only.

Both `build.ps1` and the role play WARN when a host has a LAN address and a 
`DNS =` line in its vpn config. 
Remove DNS from lan network client's vpn config to prevent resolution issues.

Split DNS uses the server addresses from the `DNS =` line via the managed
`PostUp` hook, scoped to `add_vpn_client_split_dns_domains`.

## Handshake Watchdog

WireGuard periodically re-handshakes, but doesn't re-resolve the configured hostname.

To follow endpoint dns changes, The role installs `wg-client-watchdog.timer`.
It restarts `wg-quick@<interface>` when the newest peer handshake is too old.
This re-resolves the endpoint and reapplies the DNS hooks.

To make a stale handshake a reliable failure signal on idle tunnels, the role
requires the tunnel to be continually active, or `PersistentKeepalive` to be configured.
