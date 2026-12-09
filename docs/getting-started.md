# Getting Started with Sextant

This guide walks you through installing **Sextant**, discovering a Helm chart, generating GitOps manifests, previewing rendered Kubernetes YAML offline, translating between GitOps controllers, architecting a tiered cluster repository, and using the interactive TUI.

---

## Prerequisites

- **Go 1.27 or newer** (to build from source)
- Optional: a terminal `$EDITOR` (such as `vim`, `nvim`, `nano`, or `code --wait`) if you want to edit raw override YAML from the TUI
- No `helm` CLI binary or live Kubernetes cluster is required—Sextant embeds the Helm v4 Go SDK for offline templating and 11 official CRD JSON schemas for offline validation.

---

## Installation

Clone the repository and build the `sextant` binary:

```bash
git clone <your-repo-url> sextant
cd sextant
go build -o sextant ./cmd/sextant
```

To install `sextant` onto your `$PATH` (via `$GOPATH/bin` or `$GOBIN`):

```bash
go install ./cmd/sextant
```

Verify everything is working:

```bash
sextant --version
sextant formats
```

You should see the four supported GitOps formats: `flux`, `argocd`, `fleet`, and `fleet-helmop`.

---

## Step 1: Discover and Inspect a Helm Chart

Sextant can discover charts from **Artifact Hub**, **HTTP/S Helm repositories**, **OCI registries**, or **local directories / `.tgz` archives**.

### Search Artifact Hub

```bash
# Search for charts matching "podinfo"
sextant search podinfo

# Filter to official CNCF charts sorted by stars
sextant search prometheus --official --cncf --sort stars --limit 10
```

Each result prints its `<repo>/<chart>` reference (for example, `podinfo/podinfo`), chart version, app version, source type (`helm` or `oci`), and badges (`official`, `verified`, `cncf`, `schema`, `deprecated`).

### Inspect Chart Metadata, Values, and Schema

Use `sextant inspect` on an Artifact Hub reference, an `oci://` URL, an HTTP Helm repository, or a local chart path:

```bash
# Inspect from Artifact Hub
sextant inspect podinfo/podinfo

# Inspect from an OCI registry
sextant inspect oci://ghcr.io/stefanprodan/charts/podinfo --version 6.17.0

# Inspect from an HTTP Helm repo
sextant inspect --repo https://stefanprodan.github.io/podinfo --chart podinfo

# Inspect a local chart directory or .tgz archive
sextant inspect ./my-chart
```

To print the chart's default `values.yaml` or `values.schema.json`:

```bash
sextant inspect podinfo/podinfo --show-values
sextant inspect podinfo/podinfo --show-schema
```

---

## Step 2: Generate Your First GitOps Manifests

`sextant generate` turns chart coordinates (or Kustomize/raw-YAML Git paths) and values into production-ready, schema-validated GitOps manifests.

By default, `sextant generate` prints a multi-document YAML stream to `stdout`. Pass `-o <dir>` to write individual files safely to disk.

### Generate for Flux v2

```bash
sextant generate \
  --to flux \
  --chart oci://ghcr.io/stefanprodan/charts/podinfo \
  --version 6.17.0 \
  --namespace podinfo \
  --set replicaCount=2 \
  --include-kustomization \
  -o ./deploy/podinfo-flux
```

This creates:
- `./deploy/podinfo-flux/ocirepository.yaml` (`OCIRepository` v1)
- `./deploy/podinfo-flux/helmrelease.yaml` (`HelmRelease` v2 using `spec.chartRef`, Server-Side Apply, drift detection, and retries from the default `production` preset)
- `./deploy/podinfo-flux/kustomization.yaml` (`kustomize.config.k8s.io/v1beta1`)

> **Tip:** Prefer legacy `HelmRepository` (`type: oci`) instead of `OCIRepository` + `chartRef`? Add `--flux-legacy-oci`.

### Generate for Argo CD

```bash
sextant generate \
  --to argocd \
  --chart oci://ghcr.io/stefanprodan/charts/podinfo \
  --version 6.17.0 \
  --namespace podinfo \
  --set replicaCount=2 \
  -o ./deploy/podinfo-argo
```

Notice that Sextant automatically omits the `oci://` scheme in Argo CD's `spec.source.repoURL` (`ghcr.io/stefanprodan/charts`) and splits out `chart: podinfo` as required by Argo CD.

### Generate for Rancher Fleet (`fleet.yaml` or `HelmOp`)

```bash
# Rancher Fleet bundle (fleet.yaml + separate values.yaml + optional GitRepo)
sextant generate \
  --to fleet \
  --repo https://kubernetes.github.io/ingress-nginx \
  --chart ingress-nginx \
  --version 4.12.0 \
  --namespace ingress-nginx \
  --fleet-separate-values \
  --fleet-gitrepo \
  --fleet-gitrepo-url https://github.com/my-org/fleet-bundles \
  -o ./deploy/ingress-nginx-fleet

# Rancher Fleet HelmOp (direct OCI/HTTP chart deployment without Git)
sextant generate \
  --to fleet-helmop \
  --chart oci://ghcr.io/stefanprodan/charts/podinfo \
  --version 6.17.0 \
  --namespace podinfo \
  --fleet-target label:env=prod \
  -o ./deploy/podinfo-helmop
```

### Merging Value Files and Validating Against `values.schema.json`

Pass one or more `-f` / `--values` files and repeatable `--set` overrides (later entries override earlier ones). Add `--validate-values` to validate your effective merged values against the chart's `values.schema.json`:

```bash
sextant generate \
  --to flux \
  --artifacthub podinfo/podinfo \
  -f ./base-values.yaml \
  --set replicaCount=3 \
  --validate-values
```

---

## Step 3: Preview Rendered Kubernetes YAML Offline

Before committing manifests to Git, inspect the exact Kubernetes objects Helm will render using Sextant's offline pure-Go `helm template` renderer:

```bash
# Render directly from an OCI chart
sextant template \
  --chart oci://ghcr.io/stefanprodan/charts/podinfo \
  --version 6.17.0 \
  --namespace podinfo \
  --set replicaCount=2

# Render directly from the Flux, Argo CD, or Fleet manifests you just generated
sextant template --from ./deploy/podinfo-flux

# Include CRDs, target a specific Kubernetes version, and show NOTES.txt on stderr
sextant template --from ./deploy/podinfo-flux --include-crds --kube-version 1.31.0 --show-notes
```

Template rendering runs strictly offline (`EnableDNS: false`, no cluster `lookup` calls).

---

## Step 4: Translate Existing Manifests Across GitOps Tools

Already have Flux v2, Argo CD, or Rancher Fleet manifests in your repo? Translate them any-to-any with `sextant convert`:

```bash
# Auto-detect Flux manifests and convert to Argo CD
sextant convert --from ./deploy/podinfo-flux --to argocd -o ./deploy/podinfo-converted-argo

# Convert an Argo CD Application to Rancher Fleet HelmOp targeting all clusters
sextant convert --from ./deploy/podinfo-argo --to fleet-helmop --fleet-target all

# Convert a Rancher Fleet bundle to Flux v2 (forcing input format if a directory is ambiguous)
sextant convert --from ./deploy/ingress-nginx-fleet --from-format fleet --to flux
```

### Handling Diagnostics & CI Gatekeeping

When a feature does not have a 1:1 equivalent in the target controller (for example, Flux `valuesFrom` ConfigMap/Secret refs moving to Argo CD, or controller-specific fields), Sextant emits structured diagnostics on `stderr`:

- `[info]` — informational normalization or mapping note
- `[warning]` — minor behavioral difference to review
- `[lossy]` — source field could not be faithfully represented in the target format
- `[error]` — unsupported conversion

Add `--strict` in CI pipelines to exit non-zero on any `warning`, `lossy`, or `error` diagnostic.

### Offline Validation

Run `sextant validate` on any file or directory of GitOps YAML manifests to verify CRD conformance offline:

```bash
sextant validate ./deploy
```

---

## Step 5: Architect a Tiered GitOps Cluster Repository

Flat monorepos cause CRD race conditions, circular Flux `Kustomization` references, and orphaned directories. Sextant's **Repo Layout Architect** (`sextant arch`) scaffolds clean, dependency-ordered layouts described by a `.sextant.yaml` blueprint.

### 1. Scaffold the Repository

```bash
sextant arch init \
  --to flux \
  --topology environments \
  --name prod-platform \
  --tiers crds,infrastructure,observability,apps \
  --envs dev,staging,prod \
  --git-repo https://github.com/acme/prod-platform-gitops.git \
  -o ./prod-platform
```

This scaffolds:
- `.sextant.yaml` — the repository blueprint
- `README.md` — repository summary and common commands
- `<tier>/base/kustomization.yaml` and `<tier>/overlays/<env>/kustomization.yaml`
- `clusters/<env>/<tier>.yaml` — ordered Flux `Kustomization` CRDs with `spec.dependsOn` and `wait: true` on prerequisite tiers

Push the repository, then point Flux at each environment with `flux bootstrap git --url=<repo> --path=clusters/<env>`. Bootstrap adds `clusters/<env>/flux-system/`. Sextant deliberately writes no `clusters/<env>/kustomization.yaml`, so Flux picks up both its own components and the tier files. Argo CD and Rancher Fleet layouts need one-time setup that `arch init` prints; see [Repo Layout Architect](repo-architect.md#core-concepts).

### 2. Place Workloads Contextually with `--tier` and `--env`

Pass `--tier` (and optionally `--env`) to `sextant generate`. Sextant locates `.sextant.yaml`, places the workload in the right directory, and registers it in the parent `kustomization.yaml` (preserving comments):

```bash
# Place podinfo in the shared base of the "apps" tier (deployed to all environments)
sextant generate \
  --to flux \
  --chart oci://ghcr.io/stefanprodan/charts/podinfo \
  --version 6.17.0 \
  --namespace podinfo \
  --tier apps \
  -o ./prod-platform

# Place a staging-only workload in the "apps" tier staging overlay
sextant generate \
  --to flux \
  --chart oci://ghcr.io/stefanprodan/charts/podinfo \
  --version 6.17.0 \
  --name podinfo-canary \
  --namespace podinfo-canary \
  --tier apps \
  --env staging \
  -o ./prod-platform
```

### 3. Visualize and Lint the Repository

```bash
# View the tier reconciliation DAG, sync entrypoints, workloads, and lint health
sextant arch tree ./prod-platform

# Lint for anti-patterns (flat sprawl, orphan dirs, self-referencing Flux Kustomizations, etc.)
sextant arch lint ./prod-platform --strict
```

---

## Step 6: Use the Interactive Terminal UI

Run `sextant` (or `sextant tui`) to open the interactive TUI:

```bash
sextant
```

A typical end-to-end TUI session:

1. **Home**: Press `1` to open **Browse Artifact Hub** (or `2` for HTTP/OCI, `3` for Local chart, `4` to translate existing GitOps manifests, `5` for Repo Architect).
2. **Artifact Hub**: Press `/` to search (e.g., `podinfo`), `o`/`v`/`c` to filter Official/Verified/CNCF, `s` to change sort order, and `Enter` to load the selected chart.
3. **Configure**:
   - **Tab 1 — Settings**: Edit release name, namespace, chart version (`PgUp`/`PgDn` cycles available versions), sync preset (`production` vs `minimal`), interval, and format-specific fields.
   - **Tab 2 — Common Knobs** (`F2` or `Ctrl+V`, or jump directly with `F3`): Toggle `ingress.enabled`, `persistence.enabled`, `replicaCount`, resources, and image tags with minimal-diff pruning (only keys differing from chart defaults are written).
   - **Tab 3 — All Values & YAML** (`F4`): Search every leaf key (`/`), view your minimal override diff (`u`), browse chart defaults (`d`), open your overrides in `$EDITOR` (`e`), or import an existing `values.yaml` (`i`). Live `values.schema.json` errors appear immediately.
   - Press `Ctrl+G` to jump to **Preview**.
4. **Preview**:
   - Press `1` (Flux v2), `2` (Argo CD), `3` (Fleet `fleet.yaml`), `4` (Fleet `HelmOp`), or `5`/`t` (**Helm Template**) to inspect live syntax-highlighted YAML and offline CRD validation status.
   - Press `Tab` / `]` to switch between generated files, `d` to inspect diagnostics, `y`/`Y` to copy to clipboard, and `w` or `Enter` to proceed to **Export**.
5. **Export**:
   - If a `.sextant.yaml` blueprint is detected, press `Ctrl+T` to cycle the target tier and `Ctrl+E` to cycle the target environment (`all`/base or a specific overlay).
   - Press `Ctrl+S` to save your current format/project/target/output defaults to `~/.config/sextant/config.yaml`.
   - Press `Enter` to write the files safely (existing files are never overwritten unless you toggle overwrite with `Tab`/`Ctrl+O`).

Press `?` at any time (when no text input is focused) to view the keyboard shortcuts overlay.

---

## Step 7: Save Workspace Defaults

Avoid retyping your preferred GitOps format, Argo CD project, Flux Git source, or default Ingress/Storage classes across TUI sessions:

```bash
# View current defaults and config file location
sextant config path
sextant config show

# Save your preferred workspace defaults
sextant config set defaultFormat argocd
sextant config set argoProject platform
sextant config set defaultOutputBase ./clusters/prod
sextant config set ingressClassName nginx
sextant config set storageClassName longhorn
```

When `ingressClassName` or `storageClassName` is configured, enabling `ingress.enabled` or `persistence.enabled` in the TUI's **Common Knobs** tab automatically populates the chart's corresponding class field if unset.

---

## Next Steps

- Read the [**CLI Reference**](cli-reference.md) for every command and flag.
- Explore the [**Interactive TUI Guide**](tui-guide.md) for the complete keybinding cheat sheet.
- Review [**Formats & Translation Guide**](formats-and-translation.md) to understand how Flux, Argo CD, and Fleet map sync policies, OCI URLs, and non-Helm workloads.
- Dive into [**Repo Layout Architect**](repo-architect.md) to customize `.sextant.yaml` tiers, environments, and lint rules.
- See [**Configuration, Validation & Security**](configuration-and-validation.md) for security guarantees, embedded schemas, and E2E testing.
