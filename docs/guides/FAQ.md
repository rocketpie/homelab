# FAQ

## SSH host-key verification failed

Ansible or `ssh` aborts with a stale host key after a host was reinstalled or
reprovisioned:

```text
Failed to connect to the host via ssh: ssh_askpass: exec(/usr/bin/ssh-askpass): No such file or directory Host key verification failed.
```

or:

```text
WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!
Host key verification failed.
```

To reset the stored key:

```bash
# remove the old host key
ssh-keygen -R <IP>
# scan the current key, store it in known_hosts
ssh-keyscan -H <IP> >> ~/.ssh/known_hosts
```

There's also a convenience wrapper for this:
```bash
./ssh-connect.ps1 <host> -ResetTrust
```

## Restart the VPN client

After a VPN gateway update the WireGuard client on a host may need a restart:

```bash
sudo systemctl restart wg-quick@co3d
```


