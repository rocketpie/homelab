# DNS Records Configuration Guide

## Overview

Hosts and their addresses live in `inventory/hosts.yml`, including unmanaged
hosts in the `unmanaged` group. `ansible_host` is only the connection name. The
`network` map keys are DNS suffixes and values are IP addresses; each entry
generates `<inventory_hostname>.<suffix>`:

```yaml
example-rest:
  ansible_host: example-rest.lan
  network:
    lan: 192.168.178.195
    vpn.lan: 10.13.0.13
```

That generates `example-rest.lan -> 192.168.178.195` and
`example-rest.vpn.lan -> 10.13.0.13`. Extra names come from `dns_aliases` or Docker
reverse proxy bindings and resolve using the longest matching `network` suffix.

The homelab DNS system uses two mechanisms to register DNS records:

1. **Host records** - derived from host entries in `inventory/hosts.yml`
2. **Global DNS records** - defined in `inventory/group_vars/all/dns.yml` for
   non-host names or explicit overrides

Both are processed by the `add_unbound` role and merged together into the DNS resolver.

For Docker hosts, `add_docker_reverse_proxy_bindings[*].hostnames[*]` also feeds
into the same host-level DNS alias collection automatically.
Primary names come directly from the `network` map. Extra aliases resolve
against the longest matching `network` suffix. If a host defines a `.vpn.lan`
alias through `dns_aliases` or Docker reverse proxy bindings without
`network['vpn.lan']`, the `add_unbound` run fails instead of publishing the
wrong IP.

## Global DNS Records (`dns.yml`)

### Structure

DNS records are organized by IP address, with each IP mapping to a list of hostname aliases:

```yaml
homelab_dns_records:
  "192.168.178.55":
    - "example-docker.lan"
    - "docker.backup.lan"
    - "minio.internal"
  "10.13.0.3":
    - "gateway.vpn.lan"
  "10.13.0.6":
    - "example-docker.vpn.lan"
```

**Key points:**
- Map keys are IP addresses (strings, must be quoted)
- Map values are lists of DNS names/aliases
- Multiple aliases can point to the same IP
- Prefer fully qualified names in config, for example `backup.lan` or
  `paperless.vpn.lan`
- Bare names still default to the local TLD when omitted

### Local TLD

By default, names are qualified as `{name}.lan`. To change this globally:

```yaml
homelab_dns_local_tld: "internal"  # Results in names like "example-docker.internal"
```

## Host-Level DNS Aliases

Individual hosts can define additional DNS aliases in `inventory/hosts.yml`.
Host-specific role configuration still lives in
`inventory/host_vars/{hostname}/host.yml`.

### Example: `example-rest` in `inventory/hosts.yml`

```yaml
example-rest:
  ansible_host: example-rest.lan
  network:
    lan: 192.168.178.195
    vpn.lan: 10.13.0.13
  dns_aliases:
    - "backup.lan"
    - "archive.lan"
```

**Key points:**
- `dns_aliases` is an optional list of extra names
- Each name resolves using the longest matching `network` suffix, so
  `backup.lan` uses `lan` and `backup.vpn.lan` uses `vpn.lan`
- Docker reverse proxy hostnames are collected separately, so they do not need
  to be duplicated here

### Example: Adding Aliases to `example-dns`

```yaml
example-dns:
  ansible_host: example-dns.lan
  network:
    lan: 192.168.178.193
    vpn.lan: 10.13.0.9
  dns_aliases:
    - "dns1.lan"
    - "dhcp1.lan"
```

## How It Works

When the `configure-netcontroller.yml` playbook runs:

1. **Global records are flattened**
   - IP→aliases map is converted to individual name/value pairs
   - Each alias becomes a separate DNS A record

2. **Host aliases are collected**
   - Every `network` entry generates `<inventory_hostname>.<suffix>`
   - Any `dns_aliases` entries are converted to name/value pairs
   - Any `add_docker_reverse_proxy_bindings[*].hostnames[*]` entries are also converted
     to name/value pairs
   - Alias values use the longest matching `network` suffix

3. **Records are merged**
   - Global records and host aliases are combined
   - Validated for required fields (name, value)
   - Written to Unbound config

4. **Unbound generates local-data entries**
   - Template converts each record to Unbound syntax
   - `local-data: "name. IN A ip_address"`

## Naming Conventions

### Reserved/Special Suffixes

- `.lan` - homelab TLD (IANA / ICANN reserved `.internal` for this purpose)
- `.vpn.lan` - VPN overlay subdomain within the local DNS zone
- `.local` - mDNS reserved

### Examples

| Use Case | Name | Result |
|----------|------|--------|
| Primary service | `service` | `service.lan` |
| Alternative name | `service`, `s-alias` | both resolve to same IP |
| VPN access | `service.vpn.lan` | `service.vpn.lan` resolves to VPN IP |

## Common Patterns

### Multiple names for one service

```yaml
# dns.yml
homelab_dns_records:
  "192.168.1.50":
    - "plex"
    - "media-server"
    - "movies"
```

### Service-specific aliases

```yaml
# Global: main hostname
# host_vars/myserver/host.yml:
dns_aliases:
  - "web.lan"
  - "api.lan"
  - "admin.lan"
```

## Validation

The `add_unbound` role validates all DNS records:

- `name` field must be present and non-empty
- `value` field must be present and non-empty
- `value` must be a valid IP address (parsed by Unbound)

If validation fails, the playbook will error with details about the invalid record.

## Troubleshooting

### Records not resolving

1. Check DNS records were created:
   ```pwsh
   run.ps1 configure-netcontroller.yml
   ```

2. Check Unbound config was generated:
   ```bash
   ssh <netcontroller> cat /etc/unbound/unbound.conf.d/homelab-records.conf
   ```

3. Check record format (should be `local-data:` entries)

### Changes not taking effect

- Rerun `configure-netcontroller.yml` to regenerate config
- Reload Unbound: `systemctl reload unbound`

### Ambiguous/conflicting names

- Ensure global records and host aliases don't create conflicts
- Same name pointing to different IPs will cause last-write-wins behavior
- Check logs for validation errors

