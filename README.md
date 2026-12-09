<img src="assets/icon.svg" width="64" height="64" alt="Sextant">

# Sextant

**Sextant** (`sextant`) is a Go CLI and interactive Bubble Tea v2 TUI for discovering Helm charts, translating Kubernetes deployments bidirectionally across **Flux v2**, **Argo CD**, and **Rancher Fleet** (`fleet.yaml` and `HelmOp`), rendering Helm templates offline, and architecting clean multi-tier GitOps cluster repositories.

---

## Why Sextant?

- **One Hub-and-Spoke Spec, Four GitOps Formats**: Generate or convert deployments across **Flux v2**, **Argo CD**, **Rancher Fleet (`fleet.yaml` + `GitRepo`)**, and **Rancher Fleet `HelmOp`** without memorizing each controller's CRD quirks (OCI `repoURL` schemes, `serverSideApply` bool vs. enum, Fleet relative paths, `targetNamespace` traps, etc.).
- **Schema-Validated Offline by Default**: Every generated or converted manifest is validated offline against 11 embedded upstream CRD JSON schemas (plus optional chart `values.schema.json` checks).
- **Rich Chart & Workload Discovery**: Search Artifact Hub, inspect HTTP Helm repositories, pull OCI registries, read local chart directories/archives, or configure Git Kustomize and raw YAML workloads.
- **Pure-Go Offline `helm template`**: Preview the exact Kubernetes YAML a chart (or an existing Flux/Argo/Fleet Helm manifest) will produce without a live cluster, DNS lookups, or an external `helm` binary.
- **Repo Layout Architect (`sextant arch`)**: Scaffold tiered GitOps repositories (`.sextant.yaml`) across `single-tiered`, `environments`, and `fleet-matrix` topologies, place workloads into tiers/environments with automatic Kustomize registration, and lint existing repos for monorepo anti-patterns.

---

## Quick Installation

Sextant requires **Go 1.27+**.

```bash
# Clone and build from source
git clone <your-repo-url> sextant
cd sextant
go build -o sextant ./cmd/sextant

# Optional: install into your GOPATH/bin
go install ./cmd/sextant

# Verify installation
sextant --version
sextant formats
```

---

## 60-Second Quickstart

### 1. Launch the Interactive TUI

Running `sextant` with no arguments opens the full-screen terminal UI:

```bash
sextant
```

From the Home screen, browse Artifact Hub, load an HTTP/OCI/Local/Git source, import and convert existing GitOps manifests, or design and lint a cluster repository layout.

### 2. Generate GitOps Manifests from the CLI

```bash
# Flux v2 (OCIRepository + HelmRelease) from an OCI chart
sextant generate --to flux \
  --chart oci://ghcr.io/stefanprodan/charts/podinfo \
  --version 6.17.0 \
  -n podinfo \
  --set replicaCount=2 \
  -o ./deploy/podinfo

# Argo CD Application from an HTTP Helm repository
sextant generate --to argocd \
  --repo https://kubernetes.github.io/ingress-nginx \
  --chart ingress-nginx \
  --version 4.12.0 \
  -n ingress-nginx \
  -o ./deploy/ingress-nginx

# Rancher Fleet HelmOp from Artifact Hub
sextant generate --to fleet-helmop \
  --artifacthub podinfo/podinfo \
  -n podinfo \
  --fleet-target label:env=prod
```

### 3. Convert Existing Manifests Between GitOps Tools

```bash
# Auto-detect Flux manifests and translate them to Argo CD
sextant convert --from ./deploy/podinfo --to argocd -o ./deploy/podinfo-argo
```

### 4. Render Helm Templates & Validate Offline

```bash
# Preview the Kubernetes manifests produced by an existing Flux/Argo/Fleet deployment
sextant template --from ./deploy/podinfo

# Validate any GitOps YAML directory offline against embedded CRD schemas
sextant validate ./deploy
```

### 5. Scaffold & Lint a Tiered GitOps Repository

```bash
# Scaffold a multi-environment Flux v2 repository (crds -> infrastructure -> apps)
sextant arch init --to flux --topology environments -o ./my-cluster-repo

# Place a workload directly into the apps tier (base) and register it in kustomization.yaml
sextant generate --to flux \
  --chart oci://ghcr.io/stefanprodan/charts/podinfo \
  --version 6.17.0 \
  --tier apps \
  -o ./my-cluster-repo

# Inspect the tier DAG, discovered workloads, and lint for anti-patterns
sextant arch tree ./my-cluster-repo
sextant arch lint ./my-cluster-repo
```

---

## Documentation

| Guide | What it covers |
| --- | --- |
| [**Getting Started Guide**](docs/getting-started.md) | Step-by-step tutorial covering installation, chart discovery, manifest generation, offline templating, cross-format translation, repo architecture, TUI workflow, and saved defaults. |
| [**CLI Reference**](docs/cli-reference.md) | Complete reference for every `sextant` subcommand, flag, default, format/workload alias, and exit behavior. |
| [**Interactive TUI Guide**](docs/tui-guide.md) | Walkthrough of all 8 TUI screens, 3-tab value configuration, `$EDITOR` integration, live 5-tab preview, blueprint-aware export, and full keyboard shortcut cheat sheet. |
| [**Formats & Translation Guide**](docs/formats-and-translation.md) | Detailed Flux v2, Argo CD, Rancher Fleet (`fleet.yaml` / `GitRepo`), and Fleet `HelmOp` output examples, workload kinds (`helm`, `kustomize`, `yaml`), sync presets, and translation diagnostics. |
| [**Repo Layout Architect**](docs/repo-architect.md) | `.sextant.yaml` blueprint schema, topologies (`single-tiered`, `environments`, `fleet-matrix`), contextual placement (`--tier`, `--env`), and all repository linter rules. |
| [**Configuration, Validation & Security**](docs/configuration-and-validation.md) | `~/.config/sextant/config.yaml` reference, offline CRD and `values.schema.json` validation, offline `helm template`, security invariants, and local development/E2E testing. |

See also [`examples/cluster-repo/`](examples/cluster-repo/) for a complete scaffolded multi-environment Flux v2 repository example.

---

## Supported Matrix

| Format | CLI `--to` / `--from-format` | Helm Charts (HTTP / OCI / Git) | Kustomize | Raw YAML | Embedded CRD Validation |
| --- | --- | :---: | :---: | :---: | :---: |
| **Flux v2** | `flux` | Yes (`HelmRelease` v2 + `OCIRepository`/`HelmRepository`/`GitRepository`) | Yes (`Kustomization` v1) | Yes (`Kustomization` v1) | Yes |
| **Argo CD** | `argocd` | Yes (`Application` / `ApplicationSet` `v1alpha1`) | Yes | Yes | Yes |
| **Rancher Fleet** | `fleet` | Yes (`fleet.yaml` + optional `GitRepo`) | Yes (`kustomize.dir`) | Yes (`overlays`) | Yes |
| **Rancher Fleet HelmOp** | `fleet-helmop` | Yes (`HelmOp` `v1alpha1`, HTTP & OCI) | No | No | Yes |

---

Created in [T3 Code](https://t3.codes).
