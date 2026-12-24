
# Build / CI
- wire the `tests/verify-*.ps1` checks into the build/CI path; `build.ps1` currently only runs ansible lint and syntax checks.
- `tests/verify-public-gateway-config.ps1` is manual and intentionally fails while example placeholders are present, so give it an explicit opt-in/skip flag before it runs unattended.
- warn on duplicate cross-host route hostnames; keep the per-host uniqueness assert in `add_caddy`.
- warn when vault files do not contain all required host template items (yaml schema?)

# gateway1 re-setup prod
[x] backup websites on gateway1-agent
[x] backup monitoring on gateway1-agent
[x] backup vpn on gateway2
[x] move restic1 vault data (gateway1 -> gateway)
[x] update restic1 users and retention
[x] re-setup gateway1
[x] restore vpn (scp to /opt/vpn-gateway/wg-easy/wg-easy.db)
[x] restore monitoring
[x] activate backup timers on gateway1
[x] switch vpn dns to gatway1
[x] reconnect dns, dockerhost2, james, restic1
[x] deploy websites (restore backup)
[x] test / validate
[x] re-setup gateway2-agent


- root@v22017022792944432:~# ./monitoring-restore
Missing live Kuma database: /opt/monitoring/data/kuma/kuma.db
> That error is from the safety guard at the top of monitoring-restore; it aborts before replacing anything. The restored snapshot in /opt/monitoring/backup is still intact, and live data has not been changed.
  why would restore require a live database present? 
  it should confirm live will be discarded and the backup restored, and then go.


# SSH Warning
- /opt/ansible/venv/lib/python3.12/site-packages/ansible/_internal/_ssh/_ssh_agent.py:18: CryptographyDeprecationWarning: DSA is deprecated and support will be removed in a future release. Use a more modern signature algorithm.
  from cryptography.hazmat.primitives.asymmetric.dsa import (

- can we put the keygen / keyscan dance into ssh-connect?
  ssh-keygen -R <IP>; ssh-keyscan -H <IP> >> ~/.ssh/known_hosts
  put out an error, and point to -ResetTrust or sth.
  then ssh-connect <host> -ResetTrust to reset



# VPN
- Restart the WireGuard client service (`wg-quick@co3d`) daily at 05:00 on every host managed by `add_vpn_client`, via a systemd timer in the role. The periodic restart should help mitigate required client restarts on VPN gateway update.

- regarding VPN dns and split tunneling:
  I can edit the client profiles and the default in the wg-easy admin ui. 
  is there a way in wg-easy to do this profile-based or the like?
  dns only for road-warrior clients?

- monitoring exposure: no lan → public; lan + vpn.lan → vpn; lan only → internal. 
  relies on public gateways not having a LAN address.
  => we could add publich (incl. co3d.eu) network ips, derive exposure and update the public dns using that.

- remove the initial key requirement when setting up vpn without a database. the error during deploy is unnecessary.
  generate one on the host, put it in a file. 
  chances are vpn is going to be restored and the generated init pw discarded.



- the old inventoy vpn.lan: 10.13.0.3 ip was wrong, an error popped up:
---
TASK [add_vpn_client : Validate VPN client inputs] ******************************************************************************************************************************************************
[ERROR]: Task failed: Action failed: add_vpn_client requires an Ubuntu host and a vaulted WireGuard client config with [Interface], [Peer], and an IPv4 Address entry that matches add_vpn_client_overlay_ipv4.
Origin: /workspaces/homelab/playbooks/roles/add_vpn_client/tasks/main.yml:5:7

3   when: add_vpn_client_enabled | bool
4   block:
5     - name: Validate VPN client inputs
        ^ column 7

fatal: [gateway1]: FAILED! => {
    "assertion": "add_vpn_client_config_overlay_ipv4 == (add_vpn_client_overlay_ipv4 | string | trim)",
    "changed": false,
    "evaluated_to": false,
    "msg": "add_vpn_client requires an Ubuntu host and a vaulted WireGuard client config with [Interface], [Peer], and an IPv4 Address entry that matches add_vpn_client_overlay_ipv4."
}
---
background: i've set up two vpn clients in wg-easy for each host. 
one -agent and one -prod. they have different ips. 
which one is set up depends on the active environment, when the host was installed.
i want to keep this scheme - can we prevent having to change inventory? add both?




# Deprecation warning
TASK [add_website : Record rootless runtime IDs] ********************************************************************************************************************************
[WARNING]: Deprecation warnings can be disabled by setting `deprecation_warnings=False` in ansible.cfg.
[DEPRECATION WARNING]: INJECT_FACTS_AS_VARS default to `True` is deprecated, top-level facts will not be auto injected after the change. This feature will be removed from ansible-core version 2.24.
Origin: /workspaces/homelab/playbooks/roles/add_website/tasks/main.yml:68:30

66     add_website_runtime_gid: >-
67       {{ getent_passwd[add_website_runtime_user][2] }}
68     add_website_runtime_dir: >-
                                ^ column 30

Use `ansible_facts["fact_name"]` (no `ansible_` prefix) instead.

[DEPRECATION WARNING]: INJECT_FACTS_AS_VARS default to `True` is deprecated, top-level facts will not be auto injected after the change. This feature will be removed from ansible-core version 2.24.
Origin: /workspaces/homelab/playbooks/roles/add_website/tasks/main.yml:66:30

64     add_website_runtime_uid: >-
65       {{ getent_passwd[add_website_runtime_user][1] }}
66     add_website_runtime_gid: >-
                                ^ column 30

Use `ansible_facts["fact_name"]` (no `ansible_` prefix) instead.

[DEPRECATION WARNING]: INJECT_FACTS_AS_VARS default to `True` is deprecated, top-level facts will not be auto injected after the change. This feature will be removed from ansible-core version 2.24.
Origin: /workspaces/homelab/playbooks/roles/add_website/tasks/main.yml:64:30

62 - name: Record rootless runtime IDs
63   ansible.builtin.set_fact:
64     add_website_runtime_uid: >-
                                ^ column 30

Use `ansible_facts["fact_name"]` (no `ansible_` prefix) instead.






# backup init.
Initialize the repository from gateway1 using the client env file:

set -a
. /etc/restic-client/repos.d/vpn-gateway.env
set +a

restic init





# long-term docker image update strategy?
- go
    .devcontainer/Dockerfile: ARG GO_VERSION=1.27.5
    context/monitoring/Dockerfile: ARG GO_VERSION=1.27.5

# guides/FAQ
new help page with common issues to search for 
- eg. error message 'Failed to connect to the host via ssh: ssh_askpass: exec(/usr/bin/ssh-askpass): No such file or directory Host key verification failed.' -> remove / add ssh key to known hosts
- make all playbooks work on VMs available via ssh, regardless of provisioning by the homelab proxmox, or a cloud provider.
    see eg. public-gateway-setup.md 

# Edit-Vault
 - unify Init into Edit.
 autocomplete existing vault names and missing one's where a template comment exists.
 - when editing a missing vault, only then initialize from the template.

# docs
- rename context -> docs
- move public-gateway-setup.md #Bootstrap SSH Access -> netcup-vm-provisioning, vm ssh bootstrap, etc. (and only refer to it)
- scan all other guides for named hosts (for example gateway1/gateway2) and remove them unless they are clearly examples; guides should explain the role or process regardless of host names

# renaming:
    'kea' inventory role -> 'dhcp'
    'unbound' inventory rule -> 'dns-resolver'
    'configure_disks' role -> 'set_vm_disks'
    'configure-netcontroller' play -> 'set_dns'
    'add-rest-server' play -> 'add_restic_server'

# all VMs
    MOTD
        remove 10-help-text
        add /media/DISK usage info after 50-landscape-sysinfo
        remove 50-motd-news
        move host-status here, link home/user/host-status here.

# duplicate documentation 
- restic-retention-role.md
    -> focus on role function details
- use-restic-server.md / Server-side retention config
    -> focus on extending the config, like adding a new repo or changing retention

# restic 
## server play
    - add extensive testing, including restic repository access / restore and backup
    - make sure to check if all existing repos on the host 
      have a matching local restic client repo for retention
    
# rclone sync
    - admin script should be interactive
    - show status, log path, timer interval, last run time and result,
    - option to actvivate / deactivate
    - option to run sync (up) / run sync (down)
    - option to adjust timer

## client 
    - update (ubuntu apt version 0.16.4 is < 2024!)
        - 0.17
            - skip-if-unchanged
            - reduces prune memory use
            - report snapshot size
        - 0.18 various fixes
    - use the official builds:
      https://github.com/restic/restic/releases/tag/v0.18.1
    - changes to the client, the admin scripts:
        - one script, repo details (path, repo, password, options, retention params) > config
            take a look at New-ResticSnapshot.json
            add retention params
            if a repo's path is empty, prevent snapshot / restore options
        - no parameters: interactive mode
            - show status, log path, configured repos, snapshot count and latest snapshot age. (timeout: 5s)
            - enable / disable options
            - run snapshot / restore / retention now options
            - interactive option
        - scheduler / service should just run `client.ps1 -RunSnapshot` 
        - `client.ps1 -RunRetention` should be available for retention service
        - Unify one Powershell restic-client.ps1 script to be used on windows and ubuntu servers. 
          make powershell a dependency on ubuntu servers / restic client play. 
        - client script should log backup and retention output.

# retention service     
    - refactor:
        - use restic client as a dependency, but disable timer / snapshot automation
        - instead, use timer / RunRetention automation
        - for add_restic_client_repositories, just use the local rest-server locations
        - leave path empty, so snapshot / restore won't work
        - admin script is just the restic client script


## add guide 'adding a client repo'
    - target-vm/host.yml/add_restic_client_repositories
    - target-vm/vault.yml/repository_password
    - restic-client update
    - repo init 
    - restic1/host.yml/add_restic_client_repositories
    - restic1/vault.yml/repository_password
    - restic1/vault.yml/add_restic_server_htpasswd_entries
    - restic-server update
```bash
set -a
source /etc/restic-client/repos.d/paperless.env
restic init
```

# add-docker 
    - daily scan active container versions
    - log changes


# debug, test immich restore

encoded-video (readable and writable)
library (readable and writable)
upload (readable and writable)
profile (readable and writable)
thumbs (readable and writable)
backups (readable and writable)
encoded-video has 2 folder(s)
library is missing files!
    Using storage template? You may be missing files
upload has 2 folder(s)
profile is missing files!
    You may be missing important files
thumbs has 2 folder(s)

second error:
Error: /usr/lib/postgresql/14/bin/psql non-zero exit code (3)
ERROR:  DROP DATABASE cannot run inside a transaction block


# User updates
    - set-vm-user.yml 
        update user passwords, ssh keys


# paperless: reverse-proxy CSRF Issues
    - when recovering, initial user setup fails.
    regular login fails as well.
    only when connected to https://paperless.lan/ 
    with 'CSRF verification failed. Request aborted.'

    to fix, resolve this from template
    docker-compose.env.j2:
        PAPERLESS_CSRF_TRUSTED_ORIGINS=https://paperless.lan,https://paperless.vpn.lan
        PAPERLESS_ALLOWED_HOSTS=paperless.lan,paperless.vpn.lan
