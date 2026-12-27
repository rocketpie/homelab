# Adding a Restic Client Repository

Use this checklist to add a backup source to a restic client and the matching
access and retention configuration on the restic server.

## 1. Configure the client repository

Add the repository entry and its credentials, 
see: [`restic-client-role.md`](../playbooks/restic-client-role.md#repository-config-shape), 
and follow the repository naming rules in
[`use-restic-server.md`](use-restic-server.md#repository-names).

## 2. Apply the client role

```powershell
pwsh run.ps1 add-restic-client.yml -Limit <host>
```

The installed helpers, runtime behavior, and timer defaults are documented in
[`restic-client-role.md`](../playbooks/restic-client-role.md#runtime-behavior).

## 3. Initialize the repository on first backup

Initialize the repository explicitly with `--init-if-missing` as described in
[`restic-client-role.md`](../playbooks/restic-client-role.md#repository-initialization).

## 4. Configure server-side access and retention

- Configure a new rest-server user, repository retention and password
  user: [`use-restic-server.md`](use-restic-server.md#rest-server-users).
  repo: [`use-restic-server.md`](use-restic-server.md#server-side-retention-config).
- Apply the server configuration changes only:
  see: [`rest-server-role.md`](../playbooks/rest-server-role.md#adding-a-repository-user-and-retention-without-rebuilding).

## 5. Verify and enable the backup timer

After verifying a manual backup, enable the timer with the admin helper
see: [`restic-client-role.md`](../playbooks/restic-client-role.md#runtime-behavior).
