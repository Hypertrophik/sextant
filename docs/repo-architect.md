# Repo Layout Architect (`sextant arch`)

Managing a single chart is easy; scaling a GitOps repository across CRDs, cluster infrastructure, observability, applications, and multiple environments without race conditions or directory sprawl is hard.

Sextant's **Repo Layout Architect** codifies proven multi-tier GitOps layouts using a `.sextant.yaml` blueprint at the root of your repository, scaffolds schema-validated bootstrap manifests, places workloads contextually into tiers and environments, and lints repositories for common anti-patterns.

See [`examples/cluster-repo/`](../examples/cluster-repo/) for a complete scaffolded multi-environment Flux v2 example.

---

## Core Concepts

### 1. Reconciliation Tiers (Dependency DAG)

Workloads are grouped into ordered layers so prerequisites install and become healthy before dependent workloads reconcile:

```text
[0] crds (wait: true)
  └──► [1] infrastructure (dependsOn: crds, wait: true)
         └──► [2] apps (dependsOn: infrastructure, wait: false)
```

How tier ordering is enforced per GitOps tool:
- **Flux v2**: Each tier becomes a `kustomize.toolkit.fluxcd.io/v1` `Kustomization` in `clusters/<env>/<tier>.yaml` with `spec.dependsOn` and `spec.wait: true` for prerequisite tiers.
- **Argo CD (`single-tiered`, `environments`)**: Each tier `Application` receives `argocd.argoproj.io/sync-wave: "<order>"` and is synced by a root App-of-Apps (`root-app.yaml`, one per environment for `environments`). Workloads placed into a tier inherit that sync wave if unset. Sync waves only wait for a child `Application` to become healthy once `argocd-cm` restores Application health checks (removed in Argo CD 1.8), so the scaffold ships an opt-in `bootstrap/argocd-cm-application-health.patch.yaml` to apply once per Argo CD install.
- **Argo CD (`fleet-matrix`)**: `ApplicationSet`s ignore sync waves, so by default (`argoMatrixStrategy: rolling-sync`) Sextant generates a single `ApplicationSet` over every environment × tier, labels each generated `Application` with `sextant.io/tier`, and uses a [Progressive Syncs](https://argo-cd.readthedocs.io/en/stable/operator-manual/applicationset/Progressive-Syncs/) `RollingSync` strategy with one step per tier `order`. Each step waits until the previous one is healthy. Progressive Syncs must be enabled on the ApplicationSet controller (`bootstrap/argocd-cmd-params-progressive-syncs.patch.yaml`), and `RollingSync` turns off autosync on generated Applications by design.
- **Rancher Fleet**: Each tier receives a `GitRepo` in `clusters/fleet-gitrepos/<tier>-gitrepo.yaml` pointing to `<tier>`, plus lightweight tier marker bundles in `fleet-tiers/<tier>/` (managed by `clusters/fleet-gitrepos/sextant-tiers-gitrepo.yaml`). Workloads placed into a tier are labeled `sextant.io/tier: <tier>` and declare `dependsOn` selectors matching prerequisite tiers so Fleet deploys tiers in order. The marker bundles are required: Fleet blocks a bundle whose `dependsOn` selector matches no bundle on its cluster, so without them an empty tier would stall every tier after it.

Tier Applications deploy into the `default` namespace (manifests that set `metadata.namespace` keep it), never into the Argo CD controller namespace.

### 2. Topologies

| Topology | CLI Aliases | Best For | Layout Summary |
| --- | --- | --- | --- |
| `single-tiered` | `single` | Single cluster or simple homelab | `<tier>/<app>/` directly under each tier |
| `environments` | `overlays`, `env` | Multi-environment promotion (`dev`, `staging`, `prod`) | `<tier>/base/<app>/` + `<tier>/overlays/<env>/` (Kustomize base/overlay pattern) |
| `fleet-matrix` | `matrix` | Multi-cluster Argo CD fleets | Same `<tier>/base` + `<tier>/overlays/<env>` tree; for **Argo CD**, scaffolds one `RollingSync` `ApplicationSet` over environment × tier instead of per-env `Application`s |

> **Note:** For Flux v2 and Rancher Fleet, `fleet-matrix` uses the same layout as `environments`; `fleet-matrix` only changes the Argo CD output.

---

## Scaffolded Directory Structures

### Flux v2 (`environments`)

```text
my-cluster-repo/
├── .sextant.yaml
├── README.md
├── clusters/
│   ├── dev/
│   │   ├── crds.yaml             # Flux Kustomization -> ./crds/overlays/dev
│   │   ├── infrastructure.yaml   # dependsOn: [crds], wait: true
│   │   └── apps.yaml             # dependsOn: [infrastructure]
│   ├── staging/
│   │   └── ...
│   └── prod/
│       └── ...
├── crds/
│   ├── base/kustomization.yaml
│   └── overlays/{dev,staging,prod}/kustomization.yaml   # resources: [../../base]
├── infrastructure/
│   ├── base/kustomization.yaml
│   └── overlays/{dev,staging,prod}/kustomization.yaml
└── apps/
    ├── base/kustomization.yaml
    └── overlays/{dev,staging,prod}/kustomization.yaml
```

> **Why is there no `clusters/<env>/kustomization.yaml`?**
> When you run `flux bootstrap --path=clusters/<env>`, Flux creates `clusters/<env>/flux-system/`. Flux's `kustomize-controller` auto-includes every YAML file and subdirectory (including `flux-system/`) **only when no `kustomization.yaml` exists** in `clusters/<env>/`. Adding a `kustomization.yaml` that omits `flux-system` would silently disable Flux self-management—which `sextant arch lint` actively catches via `FLUX_BOOTSTRAP_EXCLUDED`.

### Argo CD (`single-tiered`, `environments`, `fleet-matrix`)

- **`single-tiered`**: `bootstrap/root-app.yaml` (App-of-Apps), `bootstrap/<tier>-app.yaml`, `bootstrap/kustomization.yaml`, `bootstrap/argocd-cm-application-health.patch.yaml`, and `<tier>/kustomization.yaml`.
- **`environments`**: `bootstrap/<env>/root-app.yaml` (one App-of-Apps per environment), `bootstrap/<env>/<tier>-app.yaml`, `bootstrap/<env>/kustomization.yaml`, `bootstrap/argocd-cm-application-health.patch.yaml`, `<tier>/base/kustomization.yaml`, and `<tier>/overlays/<env>/kustomization.yaml`.
- **`fleet-matrix`** (default `rolling-sync`): `bootstrap/<name>-tiers-applicationset.yaml`, `bootstrap/kustomization.yaml`, `bootstrap/argocd-cmd-params-progressive-syncs.patch.yaml`, `<tier>/base/kustomization.yaml`, and `<tier>/overlays/<env>/kustomization.yaml`.
- **`fleet-matrix`** with `--argo-matrix-strategy per-tier`: the older layout with one `bootstrap/<tier>-applicationset.yaml` per tier, for clusters that cannot enable Progressive Syncs. Tier order is **not** enforced; `arch init` warns (`ARGO_PER_TIER_ORDER_UNENFORCED`) and `arch lint` reports `ARGO_APPLICATIONSET_TIER_ORDER_UNENFORCED`.

`root-app.yaml` is never listed in its own `kustomization.yaml`, so the root app does not manage itself. Apply it once (`kubectl apply -f bootstrap/root-app.yaml`, or `bootstrap/<env>/root-app.yaml`) to start the chain.

The `*.patch.yaml` files are deliberately **not** listed in any `kustomization.yaml`: `argocd-cm` and `argocd-cmd-params-cm` hold cluster-wide settings, and applying a full ConfigMap would overwrite them. Merge them in once per Argo CD install. `arch init` prints the exact commands:

```bash
# Sync waves (single-tiered / environments): restore Application health checks
kubectl -n argocd patch configmap argocd-cm --patch-file bootstrap/argocd-cm-application-health.patch.yaml

# fleet-matrix rolling-sync: enable Progressive Syncs
kubectl -n argocd patch configmap argocd-cmd-params-cm --patch-file bootstrap/argocd-cmd-params-progressive-syncs.patch.yaml
kubectl -n argocd rollout restart deployment argocd-applicationset-controller
```

### Rancher Fleet (`fleet` / `fleet-helmop`)

```text
my-fleet-repo/
├── .sextant.yaml
├── README.md
├── clusters/
│   └── fleet-gitrepos/
│       ├── kustomization.yaml
│       ├── sextant-tiers-gitrepo.yaml
│       ├── crds-gitrepo.yaml
│       ├── infrastructure-gitrepo.yaml
│       └── apps-gitrepo.yaml
├── fleet-tiers/    # Tier marker bundles carrying sextant.io/tier labels
│   ├── crds/
│   ├── infrastructure/
│   └── apps/
├── crds/           # README.md (fleet) or kustomization.yaml (fleet-helmop)
├── infrastructure/
└── apps/
```

- **`fleet`**: tier `GitRepo`s live in the controller namespace (default `fleet-default`). For `environments` / `fleet-matrix`, each tier `GitRepo` and `sextant-tiers` targets the blueprint environments (`clusterSelector` from environment labels, otherwise `clusterName`). `single-tiered` keeps Fleet's default targeting.
- **`fleet-helmop`**: `HelmOp` objects are reconciled by the Fleet controller on the management cluster, so tier `GitRepo`s live in `fleet-local` (no targets) and deliver the `HelmOp`s there. Each `HelmOp`'s own `spec.targets` picks the downstream clusters. The `sextant-tiers` marker `GitRepo` still targets the downstream environments.

---

## `.sextant.yaml` Blueprint Reference

```yaml
version: v1
name: prod-platform
format: flux                   # flux | argocd | fleet | fleet-helmop
topology: environments         # single-tiered | environments | fleet-matrix
gitRepoUrl: https://github.com/acme/prod-platform-gitops.git
gitBranch: main
controllerNamespace: ""        # optional; defaults to flux-system / argocd / fleet-default
fluxGitSourceName: flux-system # Flux GitRepository sourceRef name
argoProject: default           # Argo CD AppProject name
argoMatrixStrategy: rolling-sync # Argo CD fleet-matrix only: rolling-sync (default) | per-tier
tiers:
  - name: crds
    order: 0
    wait: true
    description: CustomResourceDefinitions and cluster prerequisites
  - name: infrastructure
    order: 1
    dependsOn:
      - crds
    wait: true
  - name: apps
    order: 2
    dependsOn:
      - infrastructure
environments:
  - name: dev
    labels:
      env: dev
  - name: staging
    labels:
      env: staging
  - name: prod
    cluster: prod-us-east-1    # optional Argo CD cluster name / Fleet clusterName
    labels:
      env: prod
```

### Validation & Discovery Rules
- **Tier & environment names** must be lowercase DNS-1123 labels (`a-z`, `0-9`, `-`, max 63 chars) and unique.
- **Tier dependency DAG**: Self-dependencies, unknown tier references, and dependency cycles are rejected. Every dependency in `dependsOn` must have a strictly lower `order` than the tier that depends on it (if a hand-written blueprint omits `order` on all tiers, Sextant automatically derives `order` from dependency depth).
- **Upward discovery**: When using `--tier` / `--env` (or opening Export in the TUI), Sextant walks upwards up to 5 parent directories looking for `.sextant.yaml`, stopping before `/`, `os.TempDir()`, and `$HOME` for safety and test isolation. Symlinked or > 1 MiB `.sextant.yaml` files are rejected. If the nearest `.sextant.yaml` exists but is invalid, `generate --tier` and the TUI Export screen report its validation error instead of acting as if no blueprint exists.
- **`argoMatrixStrategy`** must be `rolling-sync` or `per-tier`. It defaults to `rolling-sync` for Argo CD `fleet-matrix` blueprints and is omitted for other formats.

---

## Contextual Workload Placement (`--tier` / `--env`)

Place generated workloads directly into the right tier directory and automatically update parent `kustomization.yaml` files (preserving YAML comments):

```bash
# Place into shared base of the "apps" tier (all environments)
sextant generate --to flux \
  --chart oci://ghcr.io/stefanprodan/charts/podinfo --version 6.17.0 \
  -n podinfo --tier apps -o ./my-cluster-repo

# Place into a single environment overlay ("staging")
sextant generate --to flux \
  --chart oci://ghcr.io/stefanprodan/charts/podinfo --version 6.17.0 \
  --name podinfo-canary -n podinfo-canary \
  --tier apps --env staging -o ./my-cluster-repo
```

What placement automatically handles for you:
- **Flux / Argo CD**: Enables `kustomization.yaml` inside the app folder, disables per-app wrapper `flux-kustomization.yaml` (since the tier `Kustomization` manages it), places the app in `<tier>/base/<app>/` (or `<tier>/overlays/<env>/<app>/`, or `<tier>/<app>/` for `single-tiered`), and registers `<app>` in the parent `kustomization.yaml`. For Argo CD, injects `argocd.argoproj.io/sync-wave` matching the tier's `order` if not already set.
- **Rancher Fleet (`fleet`)**: Places the bundle in `<tier>/<app>/`, sets `FleetBundlePath`, disables duplicate per-app `GitRepo` (managed by `clusters/fleet-gitrepos/<tier>-gitrepo.yaml`), labels the bundle with `sextant.io/tier: <tier>`, adds `dependsOn` selectors for prerequisite tiers, and maps blueprint environment labels/cluster names onto `targetCustomizations`. Because `targetCustomizations` only customize (the `GitRepo` targets decide where a bundle deploys), `--env <env>` also appends a trailing match-all `doNotDeploy: true` entry so the bundle reaches only that environment.
- **Rancher Fleet (`fleet-helmop`)**: Places manifests in `<tier>/<app>/`, registers `<app>` in `<tier>/kustomization.yaml`, sets `spec.labels["sextant.io/tier"]` and `spec.dependsOn` for prerequisite tiers, and maps blueprint environments onto `spec.targets`.

In the TUI, open **Export** inside a blueprint repo and press `Ctrl+T` (cycle tier) and `Ctrl+E` (cycle environment) to preview the exact target path and Kustomize registration before writing.

---

## Visualizing & Linting Repositories

### `sextant arch tree [dir]`

Prints:
1. Blueprint metadata (or flags an ad-hoc GitOps repo when no `.sextant.yaml` exists)
2. The ordered **Tier Reconciliation DAG** (`dependsOn`, `wait`)
3. **Discovered Resources** split into **Sync Entrypoints** (Flux `Kustomization`, Argo bootstrap `Application`/`ApplicationSet`, Fleet `GitRepo`) and **Workloads** (`HelmRelease`, `Application`, `FleetBundle`, `HelmOp`)
4. **Layout Lint** findings

### `sextant arch lint [dir] [--strict]`

Checks any GitOps repository (with or without `.sextant.yaml`) against 12 structural and safety rules:

| Code | Severity | What It Catches | Remediation |
| --- | :---: | --- | --- |
| `BLUEPRINT_INVALID` | `error` | `.sextant.yaml` is malformed, invalid (cycle/order/name), symlinked, or > 1 MiB | Fix or regenerate a regular `.sextant.yaml` at the repo root |
| `FLUX_KUSTOMIZATION_SELF_REFERENCED` | `error` | A Flux `Kustomization` lives inside or is referenced by the `spec.path` it reconciles | Move Flux `Kustomization` CRDs to `clusters/<env>/<tier>.yaml` pointing at `./<tier>/...` |
| `FLUX_BOOTSTRAP_EXCLUDED` | `error` | A `kustomization.yaml` next to a `flux bootstrap` `flux-system/` directory omits `flux-system` from `resources:` | Delete that `kustomization.yaml` so `kustomize-controller` builds the whole dir, or add `flux-system` to `resources:` |
| `FLAT_MONOREPO_SPRAWL` | `warning` | A single directory mixes multiple distinct workloads | Isolate each workload into `<tier>/<app>/` or `<tier>/base/<app>/` |
| `ORPHAN_WORKLOAD_DIR` | `warning` | A workload or Kustomize directory is not listed in its parent `kustomization.yaml` `resources:` | Add the child directory to the parent `kustomization.yaml` |
| `MISSING_TIER_DEPENDENCY_ORDER` | `warning` | Multiple Flux `Kustomization`s lack `spec.dependsOn`, or multiple Argo CD bootstrap apps lack `argocd.argoproj.io/sync-wave` | Add `spec.dependsOn` or `sync-wave` annotations (`0`, `1`, `2`...) |
| `FLEET_TIER_MISSING_DEPENDS_ON` | `warning` | A Fleet `fleet.yaml` bundle or `HelmOp` in a dependent tier declares no `dependsOn`, so Fleet may deploy it before prerequisites | Add `dependsOn` selectors matching `sextant.io/tier` (or re-place with `sextant generate --tier <tier>`) |
| `FLEET_GITREPO_NAMESPACE_LOCK` | `warning` | A Fleet `GitRepo` sets `spec.targetNamespace` while `fleet.yaml` sets `defaultNamespace` | Remove `spec.targetNamespace` from `GitRepo` so cluster-scoped objects (CRDs, ClusterRoles) are not rejected |
| `SYMLINK_MANIFEST_IGNORED` | `warning` | A symlinked YAML file or directory exists in the repo (ignored by scanning/export for security) | Replace symlinks with regular files/directories |
| `YAML_PARSE_ERROR` | `warning` | A YAML file failed to parse | Fix YAML syntax errors |
| `ARGO_APPLICATIONSET_TIER_ORDER_UNENFORCED` | `info` | A bootstrap directory has several `ApplicationSet`s and none uses `RollingSync`, so tiers reconcile in parallel (`ApplicationSet`s ignore sync waves) | Generate one `RollingSync` `ApplicationSet` (`sextant arch init --argo-matrix-strategy rolling-sync`) |
| `DUPLICATE_ENVIRONMENT_MANIFEST` | `info` | The same workload appears in multiple directories without a shared `*/base/<name>` | Extract shared manifests into `<tier>/base/<name>` and keep overlays thin |

`sextant arch lint` exits non-zero on any `error` finding, or also on `warning`/`lossy` findings when `--strict` is passed—ideal for CI pull-request checks.
