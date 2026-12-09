# CLI Reference

Every `sextant` command, flag, default value, accepted alias, and example.

Running `sextant` with no subcommand launches the interactive terminal UI (equivalent to `sextant tui`).

```text
sextant [command] [flags]
```

Global flags provided by Cobra:
- `-h, --help` — Show help for any command
- `-v, --version` — Print the `sextant` version

---

## Common Value Conventions

### Format Names & Aliases (`--to`, `--from-format`)

| Canonical Format | Accepted Aliases | Description |
| --- | --- | --- |
| `flux` | `fluxcd`, `flux-v2`, `flux2` | Flux v2 (`HelmRelease` v2, `OCIRepository`/`HelmRepository`/`GitRepository` v1, `Kustomization` v1) |
| `argocd` | `argo`, `argo-cd` | Argo CD (`Application` / `ApplicationSet` `v1alpha1`) |
| `fleet` | `fleet-yaml`, `fleet-bundle`, `rancher-fleet` | Rancher Fleet (`fleet.yaml` + optional `GitRepo` `v1alpha1`) |
| `fleet-helmop` | `helmop`, `fleet-helmops`, `helmops` | Rancher Fleet `HelmOp` (`v1alpha1`) |

### Workload Kinds (`--workload`)

| Canonical Kind | Accepted Aliases | Supported Sources |
| --- | --- | --- |
| `helm` (default) | `""` | Artifact Hub (`--artifacthub`), HTTP Helm repo (`--repo` + `--chart`), OCI (`--chart oci://...`), Git (`--git-repo` + `--git-path`) |
| `kustomize` | `kust` | Git (`--git-repo` + `--git-path`), OCI (`--chart oci://...`) |
| `yaml` | `raw`, `raw-yaml`, `directory` | Git (`--git-repo` + `--git-path`), OCI (`--chart oci://...`) |

### Fleet Target Selectors (`--fleet-target`)

| Expression | Meaning |
| --- | --- |
| `""` or `none` | No explicit targets / targetCustomizations |
| `all` | Match all clusters (`clusterSelector: {}`) |
| `cluster:<name>` | Target a single named Fleet cluster |
| `group:<name>` | Target a Fleet ClusterGroup |
| `label:k=v[,k2=v2]` | Target clusters matching all `k=v` labels |

---

## `sextant generate`

Generate schema-validated GitOps manifests from Helm chart coordinates, Kustomize overlays, or raw Kubernetes YAML paths.

```bash
sextant generate --to <format> [flags]
```

### Flags

#### Core & Source Selection
| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--to` | | _(required)_ | Target GitOps format: `flux`, `argocd`, `fleet`, `fleet-helmop` |
| `--workload` | | `helm` | Workload kind: `helm`, `kustomize`, or `yaml` |
| `--artifacthub` | | | Artifact Hub package ref (`<repo>/<chart>`). Cannot be combined with `--repo`, `--chart`, or `--git-repo`. Helm workloads only. |
| `--repo` | | | HTTP/S Helm chart repository URL (or `oci://` base combined with `--chart`) |
| `--chart` | | | Helm chart name or full `oci://<registry>/<path>/<chart>` reference |
| `--version` | | | Helm chart version or SemVer constraint (e.g. `6.17.0` or `>=6.15.0 <7.0.0`) |
| `--git-repo` | | | Git repository URL containing the chart, Kustomize overlay, or raw YAML |
| `--git-ref` | | | Git branch or tag (e.g. `main`, `refs/tags/v1.0.0`) |
| `--git-path` | | `.` (non-Helm) | Path inside the Git repository (required with `--git-repo` for Helm; defaults to `.` for Kustomize/YAML) |
| `--name` | | chart/path name | Kubernetes resource name (normalized to DNS-1123) |
| `--release-name` | | `--name` | Helm release name |
| `--namespace` | `-n` | | Target Kubernetes namespace |
| `--controller-namespace` | | auto | GitOps controller namespace override (defaults to `flux-system`, `argocd`, or `fleet-default`) |
| `--auth-secret` | | | Kubernetes Secret name for repository/registry credentials |
| `--insecure` | | `false` | Allow insecure TLS connections to the registry/repository |

#### Values & Validation (Helm)
| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--values` | `-f` | | Values YAML file to merge (repeatable; later files override earlier ones) |
| `--set` | | | Override value as dotted `key=val` (repeatable; parses `true`/`false`/`null`/int/float/string) |
| `--values-schema` | | | Path to local `values.schema.json` to validate merged values against |
| `--validate-values` | | `false` | Fetch the chart's `values.schema.json` and validate effective merged values against it |

#### Kustomize & Raw YAML Options
| Flag | Default | Description |
| --- | --- | --- |
| `--kustomize-name-prefix` | | Kustomize `namePrefix` |
| `--kustomize-name-suffix` | | Kustomize `nameSuffix` |
| `--kustomize-image` | | Kustomize image override `[old=]new[:tag\|@digest]` (repeatable) |
| `--kustomize-component` | | Relative Kustomize component path (repeatable) |
| `--yaml-recurse` | `false` | Raw YAML (Argo CD): recursively scan subdirectories |
| `--yaml-include` | | Raw YAML (Argo CD): glob pattern of files to include |
| `--yaml-exclude` | | Raw YAML (Argo CD): glob pattern of files to exclude |
| `--fleet-yaml-overlay` | | Raw YAML (Fleet): `overlays/<name>` folder to enable (repeatable) |

#### Sync Policy & Auxiliary Files
| Flag | Default | Description |
| --- | --- | --- |
| `--preset` | `production` | Sync policy preset: `production` or `minimal` |
| `--interval` | `10m` | Reconciliation interval override (Go duration, e.g. `5m`, `1h`) |
| `--include-namespace` | `false` | Emit `namespace.yaml` when `--namespace` is set |
| `--include-kustomization` | `false` | Emit `kustomization.yaml` listing generated manifests |

#### Format-Specific Flags
| Flag | Default | Description |
| --- | --- | --- |
| `--flux-legacy-oci` | `false` | Flux: emit `HelmRepository` (`type: oci`) instead of `OCIRepository` + `chartRef` |
| `--flux-kustomization` | `false` | Flux: emit `flux-kustomization.yaml` (`kustomize.toolkit.fluxcd.io/v1`) |
| `--flux-kustomization-path` | `./deploy/<name>` | Flux `Kustomization` `spec.path` |
| `--flux-git-source` | `flux-system` | Flux `Kustomization` `GitRepository` `sourceRef.name` |
| `--argo-project` | `default` | Argo CD `AppProject` name |
| `--argo-destination` | `https://kubernetes.default.svc` | Argo CD destination cluster server URL (`http://`/`https://`) or cluster name |
| `--argo-values-repo` | | Argo CD multi-source Git repository URL for external values |
| `--argo-values-ref` | | Git ref for `--argo-values-repo` |
| `--argo-repo-secret` | `false` | Argo CD: emit repository `Secret` template (`enableOCI: "true"` for OCI) |
| `--fleet-gitrepo` | `false` | Fleet: emit parent `gitrepo.yaml` alongside `fleet.yaml` |
| `--fleet-gitrepo-url` | | Git repository URL for Fleet `GitRepo` |
| `--fleet-git-branch` | | Git branch for Fleet `GitRepo` |
| `--fleet-bundle-path` | `.` | Bundle path inside Git repository for Fleet `GitRepo` |
| `--fleet-separate-values` | `false` | Fleet: emit values into a separate `values.yaml` file |
| `--fleet-target` | | Fleet target selector (`all`, `none`, `cluster:<name>`, `group:<name>`, `label:k=v`) |

#### Output & Blueprint Placement
| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--tier` | | | Target repository tier when placing into a `.sextant.yaml` repo |
| `--env` | | `all` (base) | Target environment overlay in a `.sextant.yaml` repo |
| `--register-parent-kustomization` | | `false` | Register exported directory in parent `kustomization.yaml` when using `-o` (non-blueprint mode) |
| `--output` | `-o` | _(stdout)_ | Output directory to write generated manifests |
| `--overwrite` | | `false` | Overwrite existing files in `--output` |
| `--strict` | | `false` | Exit non-zero if any `warning`, `lossy`, or `error` diagnostic is emitted |

### Examples

```bash
# Flux v2 from HTTP Helm repo
sextant generate --to flux \
  --repo https://kubernetes.github.io/ingress-nginx \
  --chart ingress-nginx --version 4.12.0 -n ingress-nginx

# Argo CD multi-source Helm chart with external values repo
sextant generate --to argocd \
  --chart oci://ghcr.io/stefanprodan/charts/podinfo --version 6.17.0 -n podinfo \
  --argo-values-repo https://github.com/my-org/env-values.git --argo-values-ref main

# Git Kustomize overlay for Flux v2 with image override
sextant generate --to flux --workload kustomize \
  --git-repo https://github.com/my-org/apps.git --git-ref main --git-path overlays/prod \
  --kustomize-name-prefix prod- --kustomize-image ghcr.io/org/app:v2.1.0 \
  -n prod-apps

# Place into a .sextant.yaml blueprint repository
sextant generate --to flux --artifacthub podinfo/podinfo -n podinfo --tier apps -o ./my-cluster-repo
```

---

## `sextant convert`

Auto-detect and translate existing Flux v2, Argo CD, or Rancher Fleet manifests into another GitOps format.

```bash
sextant convert --from <path> --to <format> [flags]
```

### Flags

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--from` | | _(required)_ | Path to existing GitOps YAML file or directory |
| `--from-format` | | auto-detect | Force input format (`flux`, `argocd`, `fleet`, `fleet-helmop`) |
| `--to` | | _(required)_ | Target GitOps format (`flux`, `argocd`, `fleet`, `fleet-helmop`) |
| `--controller-namespace` | | auto | Override GitOps controller namespace on output |
| `--include-namespace` | | `false` | Emit `namespace.yaml` when target namespace is set |
| `--include-kustomization` | | `false` | Emit `kustomization.yaml` listing generated manifests |
| `--flux-legacy-oci` | | `false` | Flux: emit `HelmRepository` (`type: oci`) instead of `OCIRepository` + `chartRef` |
| `--flux-kustomization` | | `false` | Flux: emit `flux-kustomization.yaml` |
| `--flux-kustomization-path` | | | Flux `Kustomization` `spec.path` |
| `--flux-git-source` | | `flux-system` | Flux `Kustomization` `GitRepository` `sourceRef.name` |
| `--argo-project` | | `default` | Argo CD `AppProject` name |
| `--argo-values-repo` | | | Argo CD multi-source Git repository URL for external values |
| `--argo-values-ref` | | | Git ref for `--argo-values-repo` |
| `--argo-repo-secret` | | `false` | Argo CD: emit repository `Secret` template |
| `--fleet-gitrepo` | | `false` | Fleet: emit parent `gitrepo.yaml` alongside `fleet.yaml` |
| `--fleet-gitrepo-url` | | | Git repository URL for Fleet `GitRepo` |
| `--fleet-git-branch` | | | Git branch for Fleet `GitRepo` |
| `--fleet-bundle-path` | | `.` | Bundle path inside Git repository for Fleet `GitRepo` |
| `--fleet-separate-values` | | `false` | Fleet: emit values into a separate `values.yaml` file |
| `--fleet-target` | | | Override Fleet target selector |
| `--git-repo` | | | Git repository URL when upgrading local Fleet bundles for Flux/Argo CD |
| `--git-ref` | | | Git branch/tag override for converted Git sources |
| `--git-path` | | | Git path override for converted sources |
| `--register-parent-kustomization` | | `false` | Register exported directory in parent `kustomization.yaml` when using `-o` |
| `--output` | `-o` | _(stdout)_ | Output directory to write converted manifests (multi-spec inputs create `<output>/<name>/` subdirs) |
| `--overwrite` | | `false` | Overwrite existing files in `--output` |
| `--strict` | | `false` | Exit non-zero if any parse or render `warning`/`lossy`/`error` diagnostic is emitted |

### Examples

```bash
# Auto-detect Flux directory and translate to Argo CD
sextant convert --from ./deploy/flux-app --to argocd -o ./deploy/argo-app

# Convert Argo CD Application to Fleet HelmOp targeting all clusters
sextant convert --from ./application.yaml --to fleet-helmop --fleet-target all

# Upgrade a local Fleet bundle to Flux by supplying its Git coordinates
sextant convert --from ./fleet-bundle --to flux \
  --git-repo https://github.com/my-org/fleet-bundles.git --git-ref main --git-path apps/web
```

---

## `sextant template`

Render Helm chart templates into Kubernetes YAML manifests completely offline using the embedded Helm v4 SDK (`EnableDNS: false`, no cluster connections).

```bash
sextant template [flags]
```

Specify **exactly one** chart source: `--local`, `--from`, `--artifacthub`, `--chart oci://...`, or `--repo` + `--chart`.

### Flags

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--local` | | | Path to a local Helm chart directory or `.tgz` archive |
| `--repo` | | | HTTP/S Helm chart repository URL |
| `--chart` | | | Helm chart name or full `oci://` registry reference |
| `--version` | | | Helm chart version or OCI tag |
| `--artifacthub` | | | Artifact Hub package ref (`<repo>/<chart>`) |
| `--from` | | | Existing Flux, Argo CD, or Fleet manifest file/directory to template |
| `--from-format` | | auto-detect | Force input format when using `--from` |
| `--name` | | chart/manifest name | Helm release name |
| `--namespace` | `-n` | manifest/empty | Target Kubernetes namespace |
| `--values` | `-f` | | Values YAML file to merge on top of manifest/chart values (repeatable) |
| `--set` | | | Override value `key=val` (repeatable) |
| `--include-crds` | | `false` | Include CRD manifests from the chart's `crds/` directory |
| `--kube-version` | | | Kubernetes version for `.Capabilities.KubeVersion` (e.g. `1.31.0`) |
| `--show-notes` | | `false` | Print rendered chart `NOTES.txt` to `stderr` |
| `--insecure` | | `false` | Allow plain HTTP / insecure TLS when fetching OCI/HTTP charts |

> **Security Note:** When using `--from`, an `insecure` / `insecureSkipTLSVerify` setting inside the parsed manifest does **not** downgrade Sextant's own chart download to plain HTTP; you must explicitly pass `--insecure`.

### Examples

```bash
# Render a local chart directory with overrides and CRDs
sextant template --local ./my-chart --set replicaCount=3 -n apps --include-crds

# Render an OCI chart directly
sextant template --chart oci://ghcr.io/stefanprodan/charts/podinfo --version 6.17.0

# Render the Kubernetes YAML produced by an existing Flux/Argo/Fleet deployment
sextant template --from ./deploy/podinfo-flux --show-notes
```

---

## `sextant validate`

Validate one or more GitOps YAML files or directories offline against embedded upstream CRD schemas (multi-document YAML files supported).

```bash
sextant validate <path...>
```

Files containing no recognized GitOps CRD are reported as `SKIP` and do not fail validation. Recognized CRDs print `OK` or `FAIL` with JSON Pointer error paths, exiting non-zero if any validation error occurs.

```bash
sextant validate ./deploy/podinfo-flux ./clusters/prod
```

---

## `sextant formats`

List all registered GitOps formats, their display names, and descriptions.

```bash
sextant formats
```

---

## `sextant search`

Search public Helm charts on Artifact Hub.

```bash
sextant search [query] [flags]
```

### Flags

| Flag | Default | Description |
| --- | --- | --- |
| `--limit` | `15` | Maximum number of results to display (`1`–`60`) |
| `--offset` | `0` | Result offset for pagination |
| `--sort` | `relevance` | Sort order: `relevance`, `stars`, `last_updated` |
| `--official` | `false` | Filter to official charts only |
| `--verified` | `false` | Filter to verified publishers only |
| `--cncf` | `false` | Filter to CNCF projects only |
| `--deprecated` | `false` | Include deprecated charts |
| `--json` | `false` | Output raw JSON |

### Examples

```bash
sextant search podinfo
sextant search nginx --official --sort stars --limit 10
sextant search prometheus --cncf --json
```

---

## `sextant inspect`

Inspect Helm chart metadata, available versions, security summary (Artifact Hub), default `values.yaml`, and `values.schema.json`.

```bash
sextant inspect [target] [flags]
```

`target` can be:
- An Artifact Hub `<repo>/<chart>` reference (e.g. `podinfo/podinfo`)
- An OCI reference (`oci://ghcr.io/stefanprodan/charts/podinfo`)
- A local chart directory or `.tgz` archive (`./my-chart`)
- Or omit `target` and pass `--repo` + `--chart` for an HTTP Helm repository.

### Flags

| Flag | Default | Description |
| --- | --- | --- |
| `--repo` | | HTTP/S Helm repository URL |
| `--chart` | | Chart name (used with `--repo`) |
| `--version` | latest | Specific chart version to inspect |
| `--show-values` | `false` | Print the chart's default `values.yaml` |
| `--show-schema` | `false` | Print the chart's `values.schema.json` |
| `--json` | `false` | Output raw `ChartMetadata` JSON |
| `--insecure` | `false` | Use plain HTTP for OCI registries |

---

## `sextant config`

Inspect, update, or reset saved workspace defaults (`~/.config/sextant/config.yaml` on Linux; OS user config dir elsewhere).

Persistent flag on all `config` subcommands:
- `--config <path>` — Override config file path

### Subcommands

| Command | Description |
| --- | --- |
| `sextant config path` | Print the active config file path |
| `sextant config show` | Display active configuration as YAML |
| `sextant config set <key> <value>` | Set and persist a single config key (case-insensitive) |
| `sextant config reset` | Remove the config file and revert to built-in defaults |

See [**Configuration, Validation & Security**](configuration-and-validation.md#workspace-configuration) for all 15 supported keys.

---

## `sextant arch`

Design, scaffold, visualize, and lint tiered GitOps cluster repositories.

### `sextant arch init`

Scaffold a schema-validated GitOps repository layout and `.sextant.yaml` blueprint.

```bash
sextant arch init [flags]
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--to` | | `flux` | Target GitOps format: `flux`, `argocd`, `fleet`, `fleet-helmop` |
| `--format` | | | Alias for `--to` |
| `--topology` | | `environments` | `single-tiered` (`single`), `environments` (`overlays`/`env`), or `fleet-matrix` (`matrix`). `fleet-matrix` only differs from `environments` for Argo CD, where it generates `ApplicationSet`s. |
| `--name` | | `gitops-cluster` | Cluster/repository blueprint name |
| `--tiers` | | `crds,infrastructure,apps` | Comma-separated reconciliation tiers in dependency order |
| `--envs` | | `dev,staging,prod` (`main` for `single-tiered`) | Comma-separated environments/clusters |
| `--git-repo` | | `https://github.com/example/gitops-repo.git` | Git repository URL for Argo CD / Fleet bootstrap manifests |
| `--git-branch` | | `main` | Git branch tracked by bootstrap manifests |
| `--controller-namespace` | | auto | Override GitOps controller namespace |
| `--flux-git-source` | | `flux-system` | Flux `GitRepository` `sourceRef.name` |
| `--argo-project` | | `default` | Argo CD `AppProject` name |
| `--argo-matrix-strategy` | | `rolling-sync` | Argo CD `fleet-matrix` tier ordering: `rolling-sync` (one `ApplicationSet` with Progressive Syncs `RollingSync` steps per tier) or `per-tier` (one `ApplicationSet` per tier, unordered). Ignored for other formats/topologies. |
| `--output` | `-o` | _(stdout)_ | Output directory to scaffold repository layout |
| `--overwrite` | | `false` | Overwrite existing files in `--output` |

`arch init` prints scaffold notices to stderr, for example `ARGO_APPLICATION_HEALTH_REQUIRED` and `ARGO_PROGRESSIVE_SYNCS_REQUIRED`, with the one-time `kubectl` command each Argo CD layout needs. See [Repo Layout Architect](repo-architect.md#argo-cd-single-tiered-environments-fleet-matrix).

### `sextant arch tree [dir]`

Visualize a GitOps repository's `.sextant.yaml` tier reconciliation DAG, sync entrypoints, discovered workloads, and layout lint status. Works on both blueprint-managed and ad-hoc GitOps repositories (`dir` defaults to `.`).

| Flag | Default | Description |
| --- | --- | --- |
| `--max-files` | `20000` | Maximum number of YAML files to scan (the scan also stops at 512 MiB total) |

If `dir` is not itself a git repository but contains two or more (for example `~/Projects`), the command refuses and lists them so you can point it at one.

### `sextant arch lint [dir]`

Scan a GitOps repository (`dir` defaults to `.`) for structural anti-patterns.

| Flag | Default | Description |
| --- | --- | --- |
| `--strict` | `false` | Exit non-zero on `warning`/`lossy` findings as well as `error` findings |
| `--max-files` | `20000` | Maximum number of YAML files to scan (the scan also stops at 512 MiB total) |

See [**Repo Layout Architect**](repo-architect.md) for all lint codes and topologies.

---

## `sextant tui`

Explicitly launch the interactive terminal UI (identical to running bare `sextant`).
