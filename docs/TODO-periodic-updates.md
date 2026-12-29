# Periodic updates and dependency pins

Status: brainstorm / problem map, not an implementation plan.
Context: https://lava.security/blog/ansible-galaxy-zero-day-breach

The goal is to make builds and deployments repeatable without letting pinned
dependencies become forgotten. A pin answers “what will this build use?”; a
separate update process should answer “what changed upstream?” and propose
reviewable updates. Discovering an update should not automatically deploy it.

## Where updates enter

This is a map of the current surfaces, not yet a complete inventory.

### Development and execution toolchains

- **Dev container base and OS packages:** `.devcontainer/Dockerfile` uses
  `mcr.microsoft.com/devcontainers/base:ubuntu-24.04`, then installs Ubuntu
  packages at image-build time. The image tag and apt repository contents can
  change independently.
- **OpenCode:** the Dockerfile runs `https://opencode.ai/v2/install`; this
  selects a release channel, not a recorded patch version or artifact digest.
- **Python / Ansible:** `.devcontainer/venv-requirements.txt` lists
  `ansible-core`, `ansible-lint`, and Python libraries without versions. The
  Dockerfile upgrades `pip` and installs the current requirements. The Python
  interpreter comes from the base image.
- **Ansible collections:** `.devcontainer/collection-requirements.txt` lists
  collection names without versions. This currently includes
  `community.general`, `community.proxmox`, and `ansible.posix`; dependencies
  may be installed transitively.
- **PowerShell:** the dev container and
  `playbooks/roles/add_ansible_execution/` install `powershell` from Microsoft's
  apt repository without an exact package version. The host PowerShell
  version, Docker engine, Dev Containers CLI, and VS Code are also prerequisites
  but are managed outside this repository.
- **VS Code extensions:** `.devcontainer/devcontainer.json` names the GitLens
  extension but does not record an extension version.

### Build toolchains and language dependencies

- **Go:** `.devcontainer/Dockerfile` pins Go `1.27.5` and checks architecture-
  specific SHA-256 values. `modules/monitoring/Dockerfile` repeats the Go
  version but uses a `golang:<version>-alpine` image tag without a digest.
  `playbooks/roles/add_restic_server/defaults/main.yml` separately pins Go
  `1.24.13` and its archive checksum.
- **Go modules:** `modules/monitoring/go.mod` and `go.sum` already record
  module versions and checksums. `modules/host-monitoring/go.mod` and
  `modules/restic-monitoring/go.mod` declare Go language versions but have no
  third-party module requirements today.
- **Python, npm, and PowerShell modules:** Python requirements are currently
  floating. The execution-host role installs `@devcontainers/cli` globally
  without a package version, and uses the NodeSource `22.x` channel. There
  are no checked-in npm or PowerShell module lockfiles/manifests at present.

### Software installed by playbooks

- **Git sources:** `playbooks/roles/add_restic_server/defaults/main.yml`
  selects the `rest-server` `v0.14.0` tag.
  `playbooks/roles/add_ansible_execution/defaults/main.yml` checks out this
  repository's `main` branch. Tags and branch names are references; a full
  commit ID is a stronger repeatable source pin.
- **Release archives:** `playbooks/roles/add_rclone/defaults/main.yml` selects
  version `1.71.2`, but `playbooks/roles/add_rclone/tasks/main.yml` does not
  currently verify an archive checksum. The Go archive used by
  `add_restic_server` does have a checksum.
- **Distribution packages:** roles install packages such as `restic`,
  Docker Engine, Node.js, PowerShell, and system utilities from apt
  repositories. Most use package names with `state: present`, so the
  available package version depends on the OS release and repository state.
  `playbooks/roles/add_autoupdate/` also configures automatic apt updates; that
  is an update policy, not a lock.
- **OS and platform inputs:** Ubuntu releases, Proxmox VE, installer ISOs,
  VM images, and firmware have their own release/support lifecycles. Some are
  chosen outside the playbooks today; record them if they become automated
  inputs.

### Container images and locally built artifacts

- **Base/build images:** the dev-container base, `golang:<version>-alpine`,
  and `alpine:3.24` are tag references; they are not all digest-pinned.
- **Service images:** image references live mainly in
  `playbooks/roles/*/defaults/main.yml` and are rendered into Compose templates.
  Current examples include:
  - Paperless and Tika use `latest`; Immich uses a release channel (`v3` /
    `release`) and a separately selected model revision.
  - Caddy, wg-easy, PostgreSQL, Redis, and Gotenberg use version tags.
  - Uptime Kuma, Immich's Valkey image, and Immich's PostgreSQL image include
    digests, in addition to human-readable tags.
- **Project-built images:** `rackview` has a project version in
  `playbooks/roles/add_monitoring/defaults/main.yml` and is built from
  `modules/monitoring`; the website publishing flow uses local `:latest`
  image tags. These need a project build/release policy, not just an upstream
  image update check.

### Other update surfaces

- If CI workflows, GitHub Actions, or other automation are added, their
  action versions and runner images become dependencies too. There is no
  checked-in periodic dependency-update workflow at present.
- External service/API versions, repository signing keys, and package source
  configuration can need maintenance even when the installed package version
  stays the same.

## Ways to pin

Different inputs need different pin types; one version syntax will not cover
everything.

- **Git content:** pin a full commit ID. A release tag can remain as a comment
  or display label, but should not be the only repeatability control.
- **OCI images:** prefer a readable version tag plus `@sha256:<digest>` when
  stable deployment content matters. Treat `latest`, `release`, and similar
  channel tags as deliberate floating policies, not pins.
- **Python packages:** exact versions in a lock file, ideally with hashes for
  downloaded wheels/sdists. Also decide how to pin the Python and pip
  toolchains.
- **Ansible collections:** possible approaches include an exact Galaxy
  version plus a separately recorded trusted artifact hash, or Git source
  pinned to a full commit. A Galaxy version pin alone does not establish that
  the bytes served for that version are unchanged. Keep transitive
  collection dependencies visible as well.
- **Go:** keep module versions and `go.sum`; pin the Go toolchain and, where
  it matters, the builder image digest. The repository already checks Go
  archive hashes in two places, though those version declarations can drift.
- **Release archives:** record version, source URL, and checksum together.
- **apt packages:** decide whether the desired contract is a supported OS
  release plus timely security updates, or exact package versions from a
  snapshot/mirror. Pinning every OS package may be brittle; package update
  policy and a reproducible OS baseline may be more useful.
- **Installer channels:** choose between a stable channel that intentionally
  tracks updates and an exact version/checksum that requires an explicit bump.

Pinning and freshness should remain separate concepts: exact pins improve
repeatability, while scheduled review and security advisories keep pins from
going stale.

## Central tracking options

- Keep each authoritative pin in the native file that consumes it
  (`go.mod`, collection requirements, Dockerfile, role defaults, and so on).
  A central inventory can point to those locations and describe the source,
  pin type, update policy, and release/check endpoint without manually
  duplicating every version.
- Alternatively, explore one central lock/manifest that generates native
  requirements. That may make updates easier to see, but should not become a
  second, hand-maintained copy of the same pins.
- Generate a machine-readable inventory or SBOM from the dev-container image
  and deployed images to answer “what is actually installed?” Desired pins
  and observed versions are related, but not interchangeable. Coordinate
  this with [`TODO-monitoring.md`](TODO-monitoring.md), which already
  discusses observed versions and update availability.
- Track non-code inputs too: source/release URL, checksum or digest, upstream
  project, current pin, candidate update, support/EOL state, and last checked
  time. Identify which tools can report each field automatically and which
  need manual review.

## Scheduled fetch and propose

Possible workflow:

1. On a cadence still to be decided, query upstream release/tag feeds,
   registries, package indexes, or approved mirrors for newer candidates.
2. Compare candidates with the repository's pins and apply per-component
   policy (stable channel, patch-only, major updates require review, EOL
   alerts, and so on).
3. propose version/commit/digest/checksum changes,
   relevant release notes or security notices, and any lockfile changes.
   Fetching should discover and propose; it should not deploy to hosts.
4. Run existing checks such as `pwsh build.ps1`, plus relevant container
   builds, Go tests, and generated Compose/syntax checks.
5. Review and merge the PR, then deploy through the normal, separately
   controlled playbook workflow.

Renovate, Dependabot, or a small scheduled repository script are candidates;
coverage for Ansible/Galaxy, apt, installer channels, and image digests needs
to be checked before choosing. Updates could be grouped by ecosystem or
service, with security fixes handled sooner than routine maintenance. Avoid
auto-merging updates that affect infrastructure or persistent-data services.

There are already related loose ends in [`TODO.md`](TODO.md) (daily container
version scan) and [`TODO-monitoring.md`](TODO-monitoring.md) (update
availability). Decide whether those describe runtime observation, source-pin
updates, or both, rather than maintaining duplicate update trackers.

## Open questions

- Which dependencies need byte-for-byte repeatability, and which should
  intentionally follow a supported OS or stable release channel?
- Should Ansible collections move to Git commit pins, an approved artifact
  cache, or another controlled distribution source?
- Is the central view an inventory generated from native pins, or a
  source-of-truth manifest that generates them?
- Which updates can be grouped, and which need separate PRs and deployment
  checks?
- What cadence, severity policy, and review/merge rules keep proposals useful
  without creating update fatigue?
- Which host-managed dependencies (Docker, Dev Containers CLI, PowerShell,
  VS Code, Proxmox, firmware) are in scope for repository tracking?
