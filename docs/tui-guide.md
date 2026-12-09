# Interactive TUI Guide

Sextant includes a full-screen **Bubble Tea v2 + Lip Gloss v2** terminal user interface designed for fast chart exploration, minimal-diff value editing, live cross-format comparison, offline `helm template` inspection, and blueprint-aware export.

Launch it with:

```bash
sextant
# or explicitly:
sextant tui
```

Sextant automatically queries your terminal's background color at startup and adapts its color palette and YAML syntax highlighting for dark or light terminals.

---

## Navigation Overview

```text
                       ┌──────────────────────┐
                       │         Home         │
                       └──────────┬───────────┘
         ┌──────────────┬─────────┼─────────┬──────────────────┐
         ▼              ▼         ▼         ▼                  ▼
  [1] Artifact   [2-3] Direct  [4] Convert  [5] Repo Architect
      Hub           Source      GitOps       (Designer / Linter)
         │              │         │
         └──────────────┴────┬────┘
                             ▼
                  ┌─────────────────────┐
                  │      Configure      │
                  │  Settings / Knobs / │
                  │  All Values & YAML  │
                  └──────────┬──────────┘
                             ▼
                  ┌─────────────────────┐
                  │       Preview       │
                  │ 1 Flux | 2 Argo |   │
                  │ 3 Fleet | 4 HelmOp |│
                  │ 5 Helm Template     │
                  └──────────┬──────────┘
                             ▼
                  ┌─────────────────────┐
                  │       Export        │
                  │ (Blueprint-Aware)   │
                  └─────────────────────┘
```

### Global Keys

| Key | Action |
| --- | --- |
| `?` | Toggle the keyboard shortcuts overlay (available whenever no text input is focused) |
| `Ctrl+C` | Quit Sextant immediately from any screen |
| `Esc` | Go back one screen, cancel an inline edit, or blur a focused search box |

---

## Screen-by-Screen Guide

### 1. Home

Choose your starting workflow using `↑`/`↓` (`j`/`k`) + `Enter`, or jump immediately with `1`–`5`:

1. **Browse Artifact Hub** — Search public Helm charts with filters, sorting, and live metadata preview.
2. **From Helm Repo URL or OCI Registry** — Load a chart directly from an HTTP/S `index.yaml` repo or `oci://` registry (also switches to Local or Git sources via `F1`–`F4`).
3. **From Local Chart Directory or `.tgz`** — Inspect a local chart and supply remote GitOps coordinates during configuration.
4. **Translate Existing GitOps Manifests** — Parse an existing Flux v2, Argo CD, or Rancher Fleet file/directory and convert it to any format.
5. **Architect Cluster Repository Layout** — Design and scaffold a `.sextant.yaml` repo layout or inspect/lint an existing GitOps repository.

---

### 2. Artifact Hub Browser

- Press `/` to focus the search bar; queries debounce automatically (250 ms) as you type, or press `Enter` to search immediately and return focus to the results list.
- Toggle filters and sorting without typing:
  - `o` — Toggle **Official** charts only
  - `v` — Toggle **Verified Publisher** only
  - `c` — Toggle **CNCF** projects only
  - `s` — Cycle sort order (`relevance` → `stars` → `last_updated`)
  - `n` / `p` — Next / previous page (20 charts per page)
- Press `Enter` on a chart to download its metadata, default `values.yaml`, and `values.schema.json`, then open **Configure**.

---

### 3. Direct Source (`HTTP`, `OCI`, `Local`, `Git`)

Switch source modes with `F1`–`F4` (or `Ctrl+←` / `Ctrl+→`):

| Key | Source Mode | Inputs |
| --- | --- | --- |
| `F1` | **HTTP Helm Repo** | Repo URL, Chart Name, Version (optional) |
| `F2` | **OCI Registry** | Full `oci://registry/path/chart`, Version (optional) |
| `F3` | **Local Chart** | Local chart directory or `.tgz` archive path |
| `F4` | **Git Workload** | Git Repo URL, Git Path (default `.`), Git Ref (optional), plus Workload selector (`Kustomize` / `Raw YAML` / `Helm Chart`) |

Use `Tab` / `Shift+Tab` (or `↑` / `↓`) to move between fields, `Space` / `←` / `→` to cycle the Git workload kind, and `Enter` to load.

---

### 4. Translate Existing GitOps Manifests

Import an existing Flux v2, Argo CD, or Rancher Fleet manifest file or directory:

- Enter the path in **Manifest Path**.
- Leave **Source Format** on `Auto-detect` or cycle explicitly (`Ctrl+F`, or `Space`/`←`/`→` when focused) among `Auto-detect`, `Flux v2`, `Argo CD`, `Fleet (fleet.yaml)`, and `Fleet (HelmOp)`.
- Press `Enter` on **Parse & Translate**.
  - If a single deployment is found, Sextant jumps directly into **Configure**.
  - If multiple deployments are found, a picker lists each deployment's name, workload kind, namespace, and source kind; select one with `↑`/`↓` + `Enter`.
- Non-editable imported fields (`valuesFrom`, `dependsOn`, `ignoreDifferences`, `valuesFiles`, labels, annotations) are preserved end-to-end through Configure, Preview, and Export.

---

### 5. Configure (3-Tab Editor)

Switch between the three tabs with `F2` or `Ctrl+V` (cycle), or jump directly with `F3` (**Common Knobs**) and `F4` (**All Values & YAML**). Press `Ctrl+G` from any tab to move straight to **Preview**.

#### Tab 1: Settings
Edit core deployment settings:
- Release Name, Target Namespace, Controller Namespace (blank = auto per format)
- Chart Version (`PgUp`/`PgDn` cycles through available chart versions)
- Sync Preset (`Space` / `←` / `→` / `Enter` toggles `production` vs. `minimal`)
- Sync Interval, Auth Secret
- Argo Project, Argo Destination, Fleet Target, Fleet GitRepo URL
- For local charts: Remote Source URL (`oci://...` or `https://...`) so exported GitOps manifests reference a cluster-reachable chart while `5 Helm Template` still renders your local chart on disk.

#### Tab 2: Common Knobs
Sextant automatically inspects the chart's `values.yaml` and `values.schema.json` to surface high-signal deployment knobs grouped by category:
- **Scaling**: `replicaCount`, `replicas`, `autoscaling.*`
- **Ingress & Exposure**: `ingress.enabled`, `ingress.className`, `ingress.hosts`, `service.type`, `service.port`
- **Persistence**: `persistence.enabled`, `persistence.size`, `persistence.storageClass`
- **Resources**: CPU/memory requests and limits
- **Image**: `image.repository`, `image.tag`, `image.pullPolicy`

Controls:
- `↑`/`↓` (`j`/`k`) to move
- `Space`/`Enter` to toggle booleans, cycle enums (`←`/`→` also cycles enums), or open an inline editor for scalars/hosts
- `r` to reset the selected knob back to the chart default (pruning it from your override diff)
- **Minimal-diff pruning**: Setting a value back to the chart's default automatically removes it from your overrides so generated manifests stay clean.
- **Smart workspace defaults**: If `ingressClassName` or `storageClassName` is set in `~/.config/sextant/config.yaml`, enabling `ingress.enabled` or `persistence.enabled` automatically fills the matching class field when unset.

#### Tab 3: All Values & YAML
Three sub-views inside this tab:
- `k` — **Key Picker**: Search across up to 1,000 leaf keys from `values.yaml` (press `/` to filter by path, category, or description; `Enter` to edit; `r` to reset).
- `u` — **Override Diff**: Syntax-highlighted minimal override YAML.
- `d` — **Chart Defaults**: Syntax-highlighted default `values.yaml`.

Additional actions in Tab 3:
- `e` — Open your override YAML in `$EDITOR` (supports multi-word editor commands like `code --wait`; cleans up temp files automatically).
- `i` — Import overrides from a local `values.yaml` file.
- `x` — Clear all overrides.

If the chart publishes a `values.schema.json`, live validation errors against effective merged values are displayed automatically.

---

### 6. Preview (4 GitOps Formats + Offline Helm Template)

Compare all target formats live without leaving the screen:

| Key | Tab / Action |
| --- | --- |
| `1` | **Flux v2** |
| `2` | **Argo CD** |
| `3` | **Fleet (`fleet.yaml`)** |
| `4` | **Fleet (`HelmOp`)** |
| `5` or `t` | **Helm Template** (offline pure-Go `helm template` output, Helm workloads only) |
| `Tab` / `]` and `Shift+Tab` / `[` | Cycle between generated files (or rendered templates + `all-manifests.yaml` + `NOTES.txt` on tab 5) |
| `↑`/`↓`, `PgUp`/`PgDn` | Scroll the YAML viewport |
| `y` / `Y` | Copy active file (`y`) or all generated files as multi-doc YAML (`Y`) to clipboard |
| `d` | Toggle the translation diagnostics drawer |
| `w` or `Enter` | Proceed to **Export** (from tabs `1`–`4`) |

#### Live Format Toggles (Preview)

| Key | Applies To | Effect |
| --- | --- | --- |
| `k` | Tabs `1`–`4` | Toggle `kustomization.yaml` generation |
| `N` | Tabs `1`–`4` | Toggle `namespace.yaml` generation |
| `l` | Flux (`1`) | Toggle legacy `HelmRepository` (`type: oci`) vs. modern `OCIRepository` + `chartRef` |
| `F` | Flux (`1`) | Toggle `flux-kustomization.yaml` |
| `R` | Argo CD (`2`) | Toggle repository credential `Secret` template |
| `g` | Fleet (`3`) | Toggle parent `gitrepo.yaml` |
| `V` | Fleet (`3`) | Toggle separate `values.yaml` file vs. inline values |
| `C` | Helm Template (`5`) | Toggle `--include-crds` and re-render |
| `r` | Helm Template (`5`) | Force re-render Helm templates |

Offline CRD schema validation runs automatically on every preview render and displays pass/fail status in the preview header.

---

### 7. Export (Blueprint-Aware)

When entering Export, Sextant checks upwards from your output path (and any recently scaffolded repo) for a `.sextant.yaml` blueprint.

- **Blueprint detected**: Sextant computes the exact repository path for your chosen tier and environment, automatically sets format options (e.g. `kustomization.yaml`, Argo `sync-wave`, Fleet targets), and registers the new directory in its parent `kustomization.yaml` on write.
  - `Ctrl+T` — Cycle target tier (e.g. `crds` → `infrastructure` → `apps`)
  - `Ctrl+E` — Cycle target environment (`all`/base → `dev` → `staging` → `prod`)
- **Standalone directory**: Write files to any target directory.
  - `Ctrl+P` — Toggle registering the exported folder in a parent `kustomization.yaml` (if one exists)
- **Common Export Keys**:
  - `Tab` or `Ctrl+O` — Toggle overwrite mode (off by default to protect existing files)
  - `Ctrl+S` — Save current format, preset, interval, Argo/Fleet settings, and output base directory to `~/.config/sextant/config.yaml`
  - `Enter` — Write files to disk

---

### 8. Repo Architect (`F1` Designer / `F2` Linter & Tree)

Switch tabs with `F1` (**Designer**) and `F2` (**Linter / Tree**).

#### `F1` — Designer
- Configure Format (`Flux v2`, `Argo CD`, `Fleet (fleet.yaml)`, `Fleet (HelmOp)`), Topology (`Single-Cluster Tiered`, `Multi-Env Base + Overlays`, `Multi-Cluster Matrix`), comma-separated Tiers, Environments, Git Repo URL, and Output Directory.
- A live right-hand preview pane shows the resulting tier reconciliation DAG and planned file tree as you edit.
- Press `Ctrl+O` to toggle overwrite, and `Ctrl+G` (or `Enter` on the scaffold button) to generate, validate, and write the repository layout.

#### `F2` — Linter & Tree
- Enter any repository path and press `Enter` to inspect its `.sextant.yaml` blueprint (if present), tier DAG, discovered sync entrypoints/workloads, and anti-pattern lint findings.
- Press `Tab` to toggle focus between the path input and the scrollable report viewport; press `r` while viewing the report to refresh.
