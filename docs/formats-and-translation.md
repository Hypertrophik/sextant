# Supported Formats & Bidirectional Translation

Sextant uses a **hub-and-spoke Intermediate Representation (IR)** (`DeploymentSpec` in `internal/ir`) so any supported GitOps format can be parsed into a canonical spec and rendered cleanly into any other format without N×N pairwise translators.

```text
  Flux v2 ─────────┐                       ┌─────────► Flux v2
  Argo CD ─────────┼──► DeploymentSpec ────┼─────────► Argo CD
  Fleet (bundle) ──┤        (IR)           ├─────────► Fleet (fleet.yaml + GitRepo)
  Fleet (HelmOp) ──┘                       └─────────► Fleet (HelmOp)
```

---

## Format-by-Format Breakdown

### 1. Flux v2 (`flux`)

Default controller namespace: `flux-system`.

#### Helm Workloads
- **OCI charts (modern, default)**: Emits `OCIRepository` (`source.toolkit.fluxcd.io/v1`) + `HelmRelease` (`helm.toolkit.fluxcd.io/v2`) linked via `spec.chartRef`. Supports SemVer ranges (`ref.semver`) as well as pinned tags.
- **OCI charts (legacy, `--flux-legacy-oci`)**: Emits `HelmRepository` (`type: oci`, `url: oci://<registry>/<path>` without the chart suffix) + `HelmRelease` with `spec.chart.spec`.
- **HTTP/S Helm repos**: Emits `HelmRepository` (`source.toolkit.fluxcd.io/v1`) + `HelmRelease` (`helm.toolkit.fluxcd.io/v2`).
- **Git Helm charts**: Emits `GitRepository` (`source.toolkit.fluxcd.io/v1`) + `HelmRelease`.

Example OCI output (`ocirepository.yaml` + `helmrelease.yaml`):

```yaml
apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  url: oci://ghcr.io/stefanprodan/charts/podinfo
  ref:
    semver: ">=6.15.0 <7.0.0"
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  timeout: 5m
  releaseName: podinfo
  targetNamespace: podinfo
  chartRef:
    kind: OCIRepository
    name: podinfo
  install:
    createNamespace: true
    crds: CreateReplace
    serverSideApply: true
    remediation:
      retries: 3
  upgrade:
    crds: CreateReplace
    serverSideApply: enabled
    remediation:
      retries: 3
  driftDetection:
    mode: enabled
  values:
    replicaCount: 3
```

> **Upstream CRD detail handled automatically by Sextant:** In Flux `HelmRelease` v2, `spec.install.serverSideApply` is a **boolean** (`true`), while `spec.upgrade.serverSideApply` is an **enum string** (`"enabled" | "disabled" | "auto"`).

#### Kustomize & Raw YAML Workloads
- Emits `GitRepository` (or `OCIRepository`) + `flux-kustomization.yaml` (`kustomize.toolkit.fluxcd.io/v1`) with an explicit `spec.prune` boolean.
- Optional wrapper `flux-kustomization.yaml` (`--flux-kustomization`) is intentionally excluded from the directory's own `kustomization.yaml` `resources:` list so Flux never attempts to reconcile a `Kustomization` inside the directory it targets.

---

### 2. Argo CD (`argocd`)

Default controller namespace: `argocd`.

#### Helm Workloads
- Emits `Application` (`argoproj.io/v1alpha1`), or `ApplicationSet` (`argoproj.io/v1alpha1`) when multiple explicit cluster targets are present.
- **OCI charts**: Automatically omits the `oci://` scheme from `spec.source.repoURL` (for example, `ghcr.io/stefanprodan/charts`) and places the chart name in `spec.source.chart` and version in `spec.source.targetRevision`.
- **Multi-source values (`--argo-values-repo`)**: Emits `spec.sources` (never both `spec.source` and `spec.sources`) combining the chart source and external Git values repository with `$values/...` valueFiles.
- **Repository credential template (`--argo-repo-secret`)**: Emits a companion repository `Secret` template (including `enableOCI: "true"` for OCI registries).

Example OCI output (`application.yaml`):

```yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: podinfo
  namespace: argocd
  finalizers:
    - resources-finalizer.argocd.argoproj.io
spec:
  project: default
  source:
    repoURL: ghcr.io/stefanprodan/charts
    chart: podinfo
    targetRevision: 6.17.0
    helm:
      releaseName: podinfo
      valuesObject:
        replicaCount: 2
  destination:
    server: https://kubernetes.default.svc
    namespace: podinfo
  syncPolicy:
    automated:
      enabled: true
      prune: true
      selfHeal: true
    syncOptions:
      - CreateNamespace=true
      - ServerSideApply=true
      - Replace=true
    retry:
      limit: 3
```

#### Kustomize & Raw YAML Workloads
- **Kustomize**: Sets `spec.source.kustomize` (`namePrefix`, `nameSuffix`, `images`, `components`, `commonLabels`, `commonAnnotations`) only when non-empty. Registry port colons in image overrides (e.g. `localhost:5000/org/app:v1`) are preserved cleanly.
- **Raw YAML**: Configures `spec.source.directory` (`recurse`, `include`, `exclude`).

---

### 3. Rancher Fleet Bundle (`fleet`)

Default controller namespace (for `GitRepo`): `fleet-default`.

- Emits `fleet.yaml` plus optional separate `values.yaml` (`--fleet-separate-values`) and optional parent `gitrepo.yaml` (`fleet.cattle.io/v1alpha1`, `--fleet-gitrepo`).
- **OCI charts**: Places the full `oci://<registry>/<path>/<chart>` URI in `helm.repo` and omits `helm.chart` per Fleet conventions.
- **Durations vs. integers**: `pollingInterval` uses Go duration strings (`10m`), while `helm.timeoutSeconds` is emitted as an integer (`300`).
- **Relative bundle paths**: `kustomize.dir` and Git-sourced `helm.chart` are resolved relative to the bundle directory (`GitRepo.spec.paths`).
- **Cluster-scoped resource safety**: Sextant **never** emits `GitRepo.spec.targetNamespace` alongside `fleet.yaml` `defaultNamespace`, because Fleet treats `GitRepo.spec.targetNamespace` (`Bundle.spec.namespace`) as a strict namespace lock that rejects bundles containing CRDs, `ClusterRole`s, or `ClusterRoleBinding`s.

Example output (`fleet.yaml` + `gitrepo.yaml`):

```yaml
name: ingress-nginx
defaultNamespace: ingress-nginx
createNamespace: true
helm:
  releaseName: ingress-nginx
  repo: https://kubernetes.github.io/ingress-nginx
  chart: ingress-nginx
  version: 4.12.0
  valuesFiles:
    - values.yaml
  timeoutSeconds: 300
correctDrift:
  enabled: true
targetCustomizations:
  - name: prod
    clusterSelector:
      matchLabels:
        env: prod
    helm:
      values:
        controller:
          replicaCount: 5
```

```yaml
apiVersion: fleet.cattle.io/v1alpha1
kind: GitRepo
metadata:
  name: ingress-nginx
  namespace: fleet-default
spec:
  repo: https://github.com/org/fleet-bundles
  branch: main
  paths:
    - apps/ingress-nginx
  pollingInterval: 10m
  correctDrift:
    enabled: true
```

---

### 4. Rancher Fleet `HelmOp` (`fleet-helmop`)

Default controller namespace: `fleet-default`.

- Emits `HelmOp` (`fleet.cattle.io/v1alpha1`) for direct HTTP or OCI Helm deployments without wrapping in a Git repository.
- Non-Helm workloads (`kustomize`, `yaml`) are not supported by `HelmOp` and return diagnostic `HELMOP_NON_HELM_UNSUPPORTED`.

Example output (`helmop.yaml`):

```yaml
apiVersion: fleet.cattle.io/v1alpha1
kind: HelmOp
metadata:
  name: podinfo
  namespace: fleet-default
spec:
  defaultNamespace: podinfo
  createNamespace: true
  helm:
    releaseName: podinfo
    repo: oci://ghcr.io/stefanprodan/charts/podinfo
    version: 6.17.0
    values:
      replicaCount: 2
    timeoutSeconds: 300
  correctDrift:
    enabled: true
  pollingInterval: 10m
  helmSecretName: oci-secret
  targets:
    - name: production
      clusterSelector:
        matchLabels:
          env: production
```

---

## Sync Policy Presets (`--preset`)

| IR Field | `minimal` | `production` (default) | Flux v2 | Argo CD | Rancher Fleet |
| --- | :---: | :---: | --- | --- | --- |
| `Interval` | `10m` | `10m` | `spec.interval` | _(Argo global poll)_ | `pollingInterval` |
| `Timeout` | `5m` | `5m` | `spec.timeout` | _(sync timeout)_ | `helm.timeoutSeconds: 300` |
| `CreateNamespace` | `true` | `true` | `install.createNamespace: true` | `syncOptions: CreateNamespace=true` | `createNamespace: true` |
| `Automated` | `true` | `true` | Default reconciliation | `syncPolicy.automated.enabled: true` | Default reconciliation |
| `Prune` | `false` | `true` | `Kustomization.spec.prune: true` | `automated.prune: true` | Default bundle prune |
| `SelfHeal` | `false` | `true` | `driftDetection.mode: enabled` | `automated.selfHeal: true` | `correctDrift.enabled: true` |
| `ServerSideApply` | `false` | `true` | `install.serverSideApply: true` + `upgrade.serverSideApply: enabled` | `syncOptions: ServerSideApply=true` | _(n/a)_ |
| `CRDPolicy` | `""` | `CreateReplace` | `install.crds` & `upgrade.crds` | `Replace=true` | _(n/a)_ |
| `Retries` | `0` | `3` | `install/upgrade.remediation.retries` | `syncPolicy.retry.limit` | _(n/a)_ |

---

## Cross-Format Conversion Behavior (`sextant convert`)

### Automatic Format Detection
When `--from-format` is omitted, `sextant convert` walks the input path (skipping `.git` and symlinks; up to 200 YAML files, 10 MiB max per file) and matches against all four adapters:
- **Flux**: `HelmRelease`, `OCIRepository`, `HelmRepository`, `GitRepository`, or `kustomize.toolkit.fluxcd.io/*` `Kustomization` (never `kustomize.config.k8s.io/v1beta1`).
- **Argo CD**: `Application` or `ApplicationSet` (`argoproj.io/*`), plus companion repository `Secret`s (`enableOCI: "true"`).
- **Fleet Bundle**: `fleet.yaml` (and sibling `values.yaml` / `GitRepo`).
- **Fleet HelmOp**: `HelmOp` (`fleet.cattle.io/*`).

If a directory contains manifests from multiple GitOps tools, specify `--from-format <format>` explicitly.

### Smart Normalizations During Parse
- **Controller namespace normalization**: Standard controller namespaces (`flux-system`, `argocd`, `fleet-default`) are normalized to `""` on parse so converting Flux → Argo CD stamps `namespace: argocd` instead of leaking `flux-system`. Custom controller namespaces are preserved unless overridden with `--controller-namespace`.
- **Argo CD values precedence**: Resolved in Argo CD's native precedence order: `parameters > valuesObject > values`.
- **Argo CD OCI detection**: Recognizes OCI registries from companion repository `Secret`s (`enableOCI: "true"`) as well as scheme-less registry URL heuristics.
- **Fleet sibling values & `all` targets**: Automatically inlines sibling `values.yaml` files alongside `fleet.yaml` and maps empty `clusterSelector: {}` without inflating single-cluster deployments into unnecessary Argo CD `ApplicationSet`s.
- **Flux wrapper Kustomization**: When `HelmRelease` manifests sit next to a same-named wrapper `flux-kustomization.yaml` with an unresolved `sourceRef`, Flux parsing skips the wrapper (`FLUX_WRAPPER_KUSTOMIZATION_SKIPPED`) rather than duplicating the workload.
- **Upgrading local Fleet bundles**: When converting a local Fleet bundle to Flux or Argo CD, pass `--git-repo` (and optionally `--git-ref`, `--git-path`) so the output references a cluster-accessible Git source.

### Diagnostics & `--strict` Mode
Every parse and render operation emits structured diagnostics on `stderr`:

```text
[severity] CODE (field): message -> suggestion
```

| Severity | Meaning | Fails `--strict`? |
| --- | --- | :---: |
| `info` | Informational mapping note (e.g. skipped wrapper Kustomization, absent `values.schema.json`) | No |
| `warning` | Behavioral difference or caveat to verify | Yes |
| `lossy` | Source feature could not be represented 1:1 in the target format | Yes |
| `error` | Unsupported combination (always fails even without `--strict`) | Yes |
