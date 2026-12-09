# prod-platform

GitOps repository layout managed by **Sextant** (`.sextant.yaml`).

- **Format:** `flux`
- **Topology:** `environments`
- **Git Repo:** `https://github.com/acme/prod-platform-gitops.git` (`main`)

## Reconciliation Tiers

1. **crds** (dependsOn: `none`, wait: `true`)
2. **infrastructure** (dependsOn: `crds`, wait: `true`)
3. **observability** (dependsOn: `infrastructure`, wait: `true`)
4. **apps** (dependsOn: `observability`, wait: `false`)

## Environments / Clusters

- `dev`
- `staging`
- `prod`

## Common Commands

```bash
sextant arch tree .
sextant arch lint .
sextant generate --to flux --chart oci://ghcr.io/stefanprodan/charts/podinfo --tier apps -o .
```
