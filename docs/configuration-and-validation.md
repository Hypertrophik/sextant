# Configuration, Validation, Security & Development

This guide covers persistent workspace defaults, offline CRD and chart values validation, offline `helm template` behavior, Sextant's built-in security model, and local development / E2E testing.

---

## Workspace Configuration

Sextant stores persistent workspace defaults in your user config directory:

- **Linux**: `~/.config/sextant/config.yaml` (respects `$XDG_CONFIG_HOME`)
- **macOS**: `~/Library/Application Support/sextant/config.yaml`
- **Windows**: `%AppData%\sextant\config.yaml`

Manage it via CLI (`sextant config path|show|set|reset`) or save directly from the TUI **Export** screen with `Ctrl+S`.

### Supported Configuration Keys

All keys are matched case-insensitively by `sextant config set <key> <value>`:

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `defaultFormat` | string | `flux` | Default GitOps format (`flux`, `argocd`, `fleet`, `fleet-helmop`) |
| `defaultPreset` | string | `production` | Default sync preset (`production` or `minimal`) |
| `defaultInterval` | duration | `10m` | Default reconciliation interval |
| `defaultOutputBase` | path | `./deploy` | Base output directory suggested in TUI Export |
| `includeKustomization` | bool | `false` | Default toggle for generating `kustomization.yaml` in TUI Preview |
| `includeNamespace` | bool | `false` | Default toggle for generating `namespace.yaml` in TUI Preview |
| `fluxGitSourceName` | string | `flux-system` | Default Flux `GitRepository` `sourceRef.name` |
| `argoProject` | string | `default` | Default Argo CD `AppProject` |
| `argoDestination` | string | `https://kubernetes.default.svc` | Default Argo CD destination server URL or cluster name |
| `argoIncludeRepoSecret` | bool | `false` | Default toggle for generating Argo CD repository `Secret` templates |
| `fleetDefaultTarget` | string | `all` | Default Fleet target selector expression |
| `fleetGitRepoUrl` | string | `""` | Default Git URL for Fleet `GitRepo` manifests |
| `fleetGitBranch` | string | `main` | Default Git branch for Fleet `GitRepo` manifests |
| `ingressClassName` | string | `""` | Auto-populates `ingress.className` / `ingress.ingressClassName` when toggling `ingress.enabled` on in TUI Common Knobs |
| `storageClassName` | string | `""` | Auto-populates `persistence.storageClass` / `persistence.storageClassName` when toggling `persistence.enabled` on in TUI Common Knobs |

Example:

```bash
sextant config set defaultFormat argocd
sextant config set argoProject platform
sextant config set ingressClassName traefik
sextant config set storageClassName gp3
sextant config show
```

---

## Offline Validation

### 1. Embedded CRD JSON Schemas (`sextant validate`)

Sextant embeds 11 normalized Draft-07 JSON schemas directly inside the binary (`schemas/data/*.json`) using Go's `embed.FS`, validated via `santhosh-tekuri/jsonschema/v6`:

| Schema Key | `apiVersion` / File | `kind` |
| --- | --- | --- |
| `flux_helmrelease_v2` | `helm.toolkit.fluxcd.io/v2` | `HelmRelease` |
| `flux_helmrepository_v1` | `source.toolkit.fluxcd.io/v1` | `HelmRepository` |
| `flux_ocirepository_v1` | `source.toolkit.fluxcd.io/v1` | `OCIRepository` |
| `flux_gitrepository_v1` | `source.toolkit.fluxcd.io/v1` | `GitRepository` |
| `flux_kustomization_v1` | `kustomize.toolkit.fluxcd.io/v1` | `Kustomization` |
| `argo_application_v1alpha1` | `argoproj.io/v1alpha1` | `Application` |
| `argo_applicationset_v1alpha1` | `argoproj.io/v1alpha1` | `ApplicationSet` |
| `fleet_fleetyaml` | `fleet.yaml` | _(bundle descriptor)_ |
| `fleet_gitrepo_v1alpha1` | `fleet.cattle.io/v1alpha1` | `GitRepo` |
| `fleet_helmop_v1alpha1` | `fleet.cattle.io/v1alpha1` | `HelmOp` |
| `kustomization_v1beta1` | `kustomize.config.k8s.io/v1beta1` | `Kustomization` |

Every `sextant generate`, `sextant convert`, `sextant arch init`, and TUI Preview run automatically validates its output against these schemas before printing or writing files. You can also validate any existing manifests standalone:

```bash
sextant validate ./clusters ./apps
```

### 2. Chart `values.schema.json` Validation

When `--validate-values` or `--values-schema <path>` is passed to `sextant generate` (or automatically in TUI **Configure**), Sextant merges your minimal overrides onto the chart's default `values.yaml` (`ValidateEffectiveValues`) before validating against `values.schema.json`. This prevents false "missing required property" errors on partial overrides.

If a chart does not publish a `values.schema.json`, `--validate-values` logs `[info] VALUES_SCHEMA_ABSENT` and succeeds.

---

## Offline `helm template` Rendering

`sextant template` (and Preview tab `5 Helm Template` in the TUI) uses the embedded **Helm v4 Go SDK** (`helm.sh/helm/v4`):

- **Strictly offline**: `engine.Engine{EnableDNS: false}` with no Kubernetes REST config or `clientProvider`, preventing accidental DNS resolution or live cluster `lookup` calls.
- **No external `helm` binary needed**: Works out of the box from the single Go binary.
- **Supports any chart source**: Local chart directory or `.tgz` (`--local`), HTTP Helm repo (`--repo` + `--chart`), OCI registry (`--chart oci://...`), Artifact Hub (`--artifacthub`), or an existing Flux/Argo/Fleet manifest (`--from`).
- **Options**: `--include-crds` includes `crds/`, `--kube-version` sets `.Capabilities.KubeVersion`, and `--show-notes` prints rendered `NOTES.txt` to `stderr`.

---

## Security & Safety Guarantees

Sextant is hardened for working with third-party Helm charts, remote registries, and untrusted GitOps repositories:

- **Root-confined atomic file writes**: `export.WriteFiles`, `RegisterInParentKustomization`, and `arch.LoadBlueprint` use Go's `os.OpenRoot`, inspect targets with `Lstat` to reject symlinks (including dangling symlinks) and non-regular files, and replace files atomically via `O_EXCL` temporary files + `Rename`. Existing files are never overwritten unless `--overwrite` (or TUI `Ctrl+O`) is explicitly enabled.
- **Sandboxed JSON Schema compilation**: `jsonschema.NewCompiler()` explicitly calls `UseLoader(nil)` so untrusted `values.schema.json` files cannot fetch `file://` or remote `$ref` URIs.
- **Verified chart downloads & archive caps**:
  - HTTP clients enforce no-downgrade redirect protection (`HTTPS` → `HTTP` redirects are blocked).
  - OCI manifest/layer digests and Helm `index.yaml` SHA-256 digests are verified.
  - Archive extraction enforces decompression caps (100 MiB total, 10,000 entries), path-traversal checks, and symlink/hardlink rejection before loading into the Helm SDK.
  - Local chart directories reject symlinks that escape the chart root.
  - Disk cache uses restrictive permissions (`0700` dirs / `0600` files) with atomic writes.
- **Manifest TLS isolation**: In `sextant template --from`, an `insecure` / `insecureSkipTLSVerify` flag inside a parsed manifest is treated as an in-cluster controller hint and never silently downgrades Sextant's own transport to plain HTTP; only an explicit CLI `--insecure` flag does.
- **Terminal escape sanitization**: Untrusted remote chart metadata, manifest diagnostics, validation errors, and repository lint output are stripped of ANSI/terminal control sequences before printing to CLI or TUI.
- **Bounded directory scanning**: GitOps directory loaders skip `.git` and symlinks, cap individual YAML files at 10 MiB, and cap scanned files at 200.

---

## Local Development & Testing

### Standard Verification Suite

```bash
go mod tidy
go vet ./...
go test -v ./...
go build -o sextant ./cmd/sextant
```

Remove the temporary build binary (`rm -f ./sextant`) before committing if you built inside the repo root.

### Refreshing Embedded CRD Schemas

Official CRD JSON schemas in `schemas/data/` are pinned to specific upstream commits and normalized by [`scripts/fetch-schemas.py`](../scripts/fetch-schemas.py):

```bash
python3 scripts/fetch-schemas.py
go test ./internal/validate/...
```

### Live k3s End-to-End Tests

[`scripts/e2e-k3s.sh`](../scripts/e2e-k3s.sh) runs real reconciliation tests against ephemeral **Incus**-backed k3s VMs for **Flux v2**, **Argo CD**, and **Rancher Fleet** (using a local pull-through registry mirror `k3s-registry` and a pre-baked `k3s-base-template` VM):

```bash
# Run all three GitOps controller E2E suites sequentially
scripts/e2e-k3s.sh

# Run a single controller suite and keep VMs for debugging
scripts/e2e-k3s.sh --method flux --keep

# Run suites concurrently
scripts/e2e-k3s.sh --parallel

# Inspect all options
scripts/e2e-k3s.sh --help
```

### Package Layout

| Package | Responsibility |
| --- | --- |
| `cmd/sextant/` | Binary entrypoint delegating to `internal/cli` |
| `internal/cli/` | Cobra CLI commands and flags |
| `internal/tui/` | Bubble Tea v2 + Lip Gloss v2 interactive TUI |
| `internal/ir/` | Canonical `DeploymentSpec` IR, workload/source types, and diagnostics |
| `internal/formats/` | Bidirectional adapters (`flux/`, `argo/`, `fleet/`, `yamlutil/`) and input loader |
| `internal/sources/` | Chart discovery & verified loaders (`artifacthub/`, `helmrepo/`, `oci/`, `local/`, `cache/`) |
| `internal/values/` | `values.yaml` + `values.schema.json` knob extractor and minimal-diff pruner |
| `internal/helmtemplate/` | Pure-Go offline Helm v4 template renderer |
| `internal/validate/` | Offline embedded CRD JSON Schema and `values.schema.json` validators |
| `internal/export/` | Root-confined atomic file writer and comment-preserving parent `kustomization.yaml` updater |
| `internal/arch/` | `.sextant.yaml` blueprint, topology scaffolder, contextual placement, tree visualizer, and repo linter |
| `internal/config/` | Persistent user workspace defaults |
| `schemas/` | Embedded official CRD JSON schemas |
