# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `nr domain` manages domain names: `search`, `check`, `list`, `get`, `order`, `register`, `transfer`, `renew`, `nameservers set`, `autorenew on|off`, `lock on|off`, `dnssec`, `auth-code` and `contacts list`. Purchases are card only, show the price with tax, need the terms version (`--accept-terms`) and, with auto-renew, consent to renewal charges (`--mit-consent`); `--yes` skips the prompts. A card that needs 3-D Secure gets a portal link instead. See [docs/DOMAINS.md](docs/DOMAINS.md).
- API errors keep the `google.rpc.ErrorInfo` reason and metadata.

## [1.0.21] - 2026-11-29

### Added

- `nr cluster liqo upgrade` upgrades an existing Liqo release to the pinned Harbor chart. It applies the chart CRDs, then runs Helm with `--reset-then-reuse-values` so the cluster id and provider values stay. It does not ask for a hypervisor token. Run it on the agent together with `nr cluster operator upgrade`.

## [1.0.20] - 2026-11-29

### Changed

- Pin Liqo and liqoctl to `v0.0.0-6870864e` (`oci://harbor.noderings.com/nrings/liqo:0.0.0-6870864e`). This is the build running on neo. A provider that does not serve one custom resource no longer blocks reflection of the others.
- Pin `nr cluster register` / `nr cluster operator upgrade` operator charts to Proxmox, SolusVM, VirtFusion, and Pterodactyl `0.1.13`. Harbor image tags are `v0.1.13`. The operators keep their state under the annotation Liqo preserves, so they no longer re-handle every resource each minute; this fixes slow reinstalls and consoles that time out.

### Fixed

- Concurrent API calls refresh an expired token once.

## [1.0.19] - 2026-11-23

### Changed

- The generated API client contains only the backend operations the CLI calls. CI fails if an operation that is not on `scripts/openapi-allowlist.txt` is generated.

## [1.0.18] - 2026-11-22

### Changed

- Pin `nr cluster register` / `nr cluster operator upgrade` operator charts to Proxmox, SolusVM, VirtFusion, and Pterodactyl `0.1.12`. Harbor image tags are `v0.1.12`.

## [1.0.16] - 2026-10-03

### Added

- `nr cluster register --pterodactyl` installs the game server operator. Use it alone, or with `--hypervisor-driver`. The panel URL, application key, client key, and panel user id are prompted unless set with flags or `PTERODACTYL_*`. `nr cluster install-pterodactyl` adds it later. `nr cluster install-hypervisor` adds one hypervisor on an agent that was registered for game servers only.

## [1.0.15] - 2026-09-16

### Changed

- Pin `nr cluster register` / `nr cluster operator upgrade` operator charts to Proxmox, SolusVM, and VirtFusion `0.1.9` (hook provider Secret injection; new installs and upgrades only — existing agents stay until upgrade / `--reinstall-operator`). Harbor image tags are `v0.1.9`.

## [1.0.14] - 2026-09-14

### Added

- `nr cluster operator upgrade` bumps hypervisor CRD + operator Helm charts and the Harbor `v*` image tag while reusing cluster Secrets (no hypervisor token prompt). `nr cluster register --resume --reinstall-operator` does the same when credentials are not passed; pass `PROXMOX_*` / an instances file only to rotate tokens.

### Fixed

- Operator upgrade on agents that installed Proxmox CRDs as the operator subchart applies the standalone CRD chart in place instead of failing Helm ownership checks, and annotates those CRDs so Helm does not delete them when `crds.enabled=false`.
- In-place operator upgrade uses Helm `--reset-then-reuse-values` so new chart keys (hooks, exporter image) apply while instance Secrets stay reused.
- Operator upgrade pins `vncGateway.image.repository` to Harbor (retired `harbor.nrings.io` values cannot stick) and waits for the Proxmox exporter Deployment the same way VirtFusion/SolusVM already did.
- `nr cluster operator upgrade` prepends `~/.nr/bin` so Helm installed by `nr cluster register` is found without extra PATH setup.

## [1.0.13] - 2026-09-14

### Changed

- Pin `nr cluster register` operator charts to Proxmox `0.1.3`, SolusVM `0.1.4`, VirtFusion `0.1.8` (new installs only; existing agents stay on their current Helm release until `--reinstall-operator`). Harbor image tags are `v0.1.3` / `v0.1.4` / `v0.1.8` so they do not collide with the Helm OCI chart tags.

## [1.0.12] - 2026-09-04

### Added

- Route inbound peering through the Liqo API server proxy when the provider API is not publicly reachable (NAT / RFC1918 `--agent-ip`).

### Fixed

- Unoffload `vnc-gateway` before DeleteAgent and wipe leftover mothership ForeignCluster / tenant / operator objects (and stuck Liqo finalizers) on deregister, including `--skip-api`.
- Remap an existing NamespaceOffloading when the remote namespace name changed so a new agent ID can register on the same host.

### Changed

- Pin Liqo to `v0.0.0-3f1654f0`.

## [1.0.11] - 2026-09-02

### Changed

- Require `--org-id` (or `NR_ORGANIZATION_ID`) for `nr cluster register`. The CLI no longer lists organizations to pick a provider tenant. Authenticate with a service-account token (`NR_API_TOKEN`); `--org-id` only sets `X-Organization-ID` and cannot replace a valid token.

## [1.0.10] - 2026-09-02

### Changed

- Pin Liqo install images to public Harbor `nrings` so `nr cluster register` can pull without credentials.

## [1.0.9] - 2026-09-02

### Changed

- Persist the hypervisor driver on the agent during `nr cluster register`.
- Pull Liqo, operators, and VNC gateway from the public Harbor `nrings` project.

## [1.0.8] - 2026-08-31

### Changed

- Echo all CLI token and sudo prompts. Block leftover-k3s re-register.

## [1.0.7] - 2026-08-29

### Changed

- Echo VirtFusion Global API token and User API token while pasting so it is obvious the paste landed.

## [1.0.6] - 2026-08-29

### Changed

- VirtFusion `nr cluster register` collects a client username, numeric user id, and User API token (Account → API) in addition to the Global Admin token. Pin the VirtFusion operator chart to 0.1.4.

## [1.0.5] - 2026-08-28

### Changed

- Drop `--organization-id` / `NR_ORGANIZATION_ID`. Authenticated commands list organizations and use the account's provider organization (a user has one).

## [1.0.4] - 2026-08-28

### Changed

- Skip hypervisor API TLS verification on install for VirtFusion, Proxmox, and SolusVM. No flag or env var is required.

## [1.0.3] - 2026-08-28

### Changed

- Pin operator image registry to harbor.noderings.com

## [1.0.2] - 2026-08-27

### Changed

- Echo the VirtFusion API token while pasting
- Strip trailing `/` from Proxmox, VirtFusion, and SolusVM API URLs
- Issue Mimir write tokens via API instead of prompting
- Fail register if `--agent-ip` is not on a local interface

## [1.0.1] - 2026-08-27

### Added

- `--organization-id` / `NR_ORGANIZATION_ID` sends `X-Organization-ID` so OAuth logins hit the provider tenant, not the default client org. `nr cluster register` lists provider orgs and selects when the flag is omitted.

## [1.0.0]

### Added

- `nr` CLI for provider authentication, agents, service accounts, and cluster registration
- `nr cluster register` with Proxmox, VirtFusion, and SolusVM 2 hypervisor drivers
- Checkpoint/resume, verify, status, health, logs, debug, and deregister
- GitHub Release installer (`scripts/install.sh`) and GoReleaser multi-arch binaries

## [0.1.0] - TBD

Initial public release.
