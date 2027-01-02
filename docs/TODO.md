# Autoinstall seeding
- roll ansible API key with new permissions


# SSH Warning
- /opt/ansible/venv/lib/python3.12/site-packages/ansible/_internal/_ssh/_ssh_agent.py:18: CryptographyDeprecationWarning: DSA is deprecated and support will be removed in a future release. Use a more modern signature algorithm.
  from cryptography.hazmat.primitives.asymmetric.dsa import (

-> ansible internal? ignore until fixed upstream 

# Monitoring
- monitoring exposure: no lan → public; lan + vpn.lan → vpn; lan only → internal. 
  relies on public gateways not having a LAN address.
  => we could add public (incl. co3d.eu) network ips, derive exposure and update the public dns using that.

- rethink service monitoring, motd, and the host status service:
    eg. 'automatic-updates' isn't a 'monitor' - it's a capability (capa) of the host, to stay up-to-date.
    motd / host-status should show this capability is: planned? present? alive? 
    the host status service makes alive? visible externally, while rackview shows all planned capas.
    restic-retention is the capa to keep backups from becoming stale or unlimited. 
    wether that capa is theory is inventory, even installed is host-status or actually alive is monitoring.
    let's (re)view these three as parts of the same solution.
    maybe we can combine host status script, service and discovery (ctrl+f configure_motd_known_units / unit_allowed_for_roles). 
    goal: no magic configure_motd_planned_services etc.

# long-term ansible, docker image, go etc. update strategy?
- go
    .devcontainer/Dockerfile: ARG GO_VERSION=1.27.5
    modules/monitoring/Dockerfile: ARG GO_VERSION=1.27.5

# renaming:
    'kea' inventory role -> 'dhcp'
    'unbound' inventory rule -> 'dns-resolver'
    'configure_disks' role -> 'set_vm_disks'
    'configure-netcontroller' play -> 'set_dns'
    'add-rest-server' play -> 'add_restic_server'
    'vm' inventory group:
        gateways are VMs, but not Proxmox VMs.
        Consolidate the inventory groups, then remove the gateway-specific target
        from updates and MOTD (`vm:gateway`) in favor of the consolidated group.

# MOTD
    remove add_admin_scripts legacy host-status fallback once all hosts
    have /etc/update-motd.d/60-host-status from configure_motd

# restic 
## server play
    - add extensive testing, including restic repository access / restore and backup
    - make sure to check if all existing repos on the host 
      have a matching local restic client repo for retention
    
## rclone sync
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
        - carry the explicit `--init-if-missing` first-backup repository
          initialization behavior into the unified client
        - Unify one Powershell restic-client.ps1 script to be used on windows and ubuntu servers. 
          make powershell a dependency on ubuntu servers / restic client play. 
        - client script should log backup and retention output.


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

- immich and paperless only have the generic restic-restore-<name> helper; 
  there are no app-specific immich-restore / paperless-restore wrappers in the repo
  Paperless restores /media/paperless-data/export directly with restic-restore-paperless. 
  Recovery is then the manual export/import procedure in docs/guides/paperless-recovery.md, not a live-service wrapper.
  
  Immich restores /media/immich-data/library directly with restic-restore-immich; its PostgreSQL data is not part of restic.  

  add app-specific restore wrappers for them — particularly Immich, since its library is live data consumed by the running stack.


# User updates
    - set-vm-user.yml 
        update host_users from inventory/vault on existing VMs: passwords from
        host_user_passwords (respect lock_passwd), sudo rules and ssh keys.
        Needed for existing hosts such as admin1 where autoinstall already ran.


# paperless: reverse-proxy CSRF Issues
    - when recovering, initial user setup fails.
    regular login fails as well.
    only when connected to https://paperless.lan/ 
    with 'CSRF verification failed. Request aborted.'

    to fix, resolve this from template
    docker-compose.env.j2:
        PAPERLESS_CSRF_TRUSTED_ORIGINS=https://paperless.lan,https://paperless.vpn.lan
        PAPERLESS_ALLOWED_HOSTS=paperless.lan,paperless.vpn.lan
