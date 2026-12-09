package flux_test

import (
	"testing"

	"sextant/internal/formats/flux"
	"sextant/internal/ir"
)

func TestDetectAndParseFlux(t *testing.T) {
	adapter := flux.New()

	ociFiles := []ir.InputFile{
		{
			Path: "ocirepository.yaml",
			Content: []byte(`apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 5m
  url: oci://ghcr.io/stefanprodan/charts/podinfo
  ref:
    semver: ">=6.15.0"
  secretRef:
    name: oci-auth
`),
		},
		{
			Path: "helmrelease.yaml",
			Content: []byte(`apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  releaseName: podinfo-rel
  targetNamespace: apps
  chartRef:
    kind: OCIRepository
    name: podinfo
  install:
    createNamespace: true
    crds: CreateReplace
    serverSideApply: true
  upgrade:
    serverSideApply: enabled
    cleanupOnFail: true
  driftDetection:
    mode: enabled
    ignore:
      - paths:
          - /spec/replicas
        target:
          kind: Deployment
  values:
    replicaCount: 3
  valuesFrom:
    - kind: ConfigMap
      name: podinfo-cfg
      valuesKey: values.yaml
  dependsOn:
    - name: ingress-nginx
  postRenderers:
    - kustomize:
        patches: []
`),
		},
	}

	if !adapter.Detect(ociFiles) {
		t.Fatalf("expected Flux Detect to match OCIRepository + HelmRelease")
	}

	parsed, err := adapter.Parse(ociFiles)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if len(parsed.Specs) != 1 {
		t.Fatalf("expected 1 spec, got %d", len(parsed.Specs))
	}
	spec := parsed.Specs[0]
	if spec.Source.Kind != ir.SourceOCI || spec.Source.FullOCIURL() != "oci://ghcr.io/stefanprodan/charts/podinfo" ||
		spec.Source.Version != ">=6.15.0" || spec.Source.AuthSecretRef != "oci-auth" {
		t.Fatalf("unexpected OCI source: %+v", spec.Source)
	}
	if spec.TargetNamespace != "apps" || spec.ControllerNamespace != "" || !spec.Sync.ServerSideApply || !spec.Sync.SelfHeal || !spec.Sync.Atomic {
		t.Fatalf("unexpected spec fields/sync: %+v", spec)
	}
	if len(spec.ValuesFrom) != 1 || len(spec.DependsOn) != 1 || len(spec.IgnoreDifferences) != 1 {
		t.Fatalf("expected valuesFrom/dependsOn/ignoreDifferences preserved: %+v", spec)
	}
	assertParseDiagCode(t, parsed.Diagnostics, "FLUX_POST_RENDERERS_UNMAPPED")

	// Legacy v2beta2 + HelmRepository OCI + unresolved sourceRef test
	legacyAndUnresolved := []ir.InputFile{
		{
			Path: "all.yaml",
			Content: []byte(`apiVersion: source.toolkit.fluxcd.io/v1beta2
kind: HelmRepository
metadata:
  name: legacy-oci
  namespace: custom-flux
spec:
  interval: 5m
  type: oci
  url: oci://ghcr.io/stefanprodan/charts
---
apiVersion: helm.toolkit.fluxcd.io/v2beta2
kind: HelmRelease
metadata:
  name: podinfo-legacy
  namespace: custom-flux
spec:
  interval: 5m
  chart:
    spec:
      chart: podinfo
      version: 6.17.0
      sourceRef:
        kind: HelmRepository
        name: legacy-oci
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: broken-ref
  namespace: flux-system
spec:
  interval: 5m
  chartRef:
    kind: OCIRepository
    name: missing-oci
`),
		},
	}

	parsed2, err := adapter.Parse(legacyAndUnresolved)
	if err != nil {
		t.Fatalf("Parse multi-doc error: %v", err)
	}
	if len(parsed2.Specs) != 2 {
		t.Fatalf("expected 2 specs, got %d", len(parsed2.Specs))
	}
	if parsed2.Specs[0].Source.Kind != ir.SourceOCI || parsed2.Specs[0].ControllerNamespace != "custom-flux" {
		t.Fatalf("unexpected legacy OCI spec: %+v", parsed2.Specs[0])
	}
	assertParseDiagCode(t, parsed2.Diagnostics, "FLUX_API_VERSION_UPGRADED")
	assertParseDiagCode(t, parsed2.Diagnostics, "FLUX_UNRESOLVED_SOURCE_REF")
}

func TestDetectAndParseFluxKustomizationAndWrapperSkip(t *testing.T) {
	adapter := flux.New()

	// Kubernetes kustomization.yaml must NOT be detected as a Flux Kustomization CRD.
	k8sKust := []ir.InputFile{{
		Path: "kustomization.yaml",
		Content: []byte(`apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - deployment.yaml
`),
	}}
	if adapter.Detect(k8sKust) {
		t.Fatalf("expected kustomize.config.k8s.io/v1beta1 Kustomization NOT to trigger Flux Detect")
	}

	kustFiles := []ir.InputFile{
		{
			Path: "gitrepository.yaml",
			Content: []byte(`apiVersion: source.toolkit.fluxcd.io/v1
kind: GitRepository
metadata:
  name: my-apps
  namespace: flux-system
spec:
  interval: 5m
  url: https://github.com/org/apps
  ref:
    branch: main
`),
		},
		{
			Path: "flux-kustomization.yaml",
			Content: []byte(`apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: web-overlay
  namespace: flux-system
spec:
  interval: 10m
  path: ./overlays/prod
  prune: true
  targetNamespace: prod
  sourceRef:
    kind: GitRepository
    name: my-apps
  dependsOn:
    - name: db
  namePrefix: prod-
  commonMetadata:
    labels:
      tier: web
  images:
    - name: ghcr.io/org/web
      newTag: v1.2.3
  patches:
    - patch: "[]"
`),
		},
	}

	if !adapter.Detect(kustFiles) {
		t.Fatalf("expected Flux Detect to match Flux Kustomization")
	}
	parsed, err := adapter.Parse(kustFiles)
	if err != nil {
		t.Fatalf("Parse Kustomization error: %v", err)
	}
	if len(parsed.Specs) != 1 {
		t.Fatalf("expected 1 spec, got %d", len(parsed.Specs))
	}
	spec := parsed.Specs[0]
	if spec.EffectiveWorkloadKind() != ir.WorkloadKustomize ||
		spec.Source.Kind != ir.SourceGit ||
		spec.Source.RepoURL != "https://github.com/org/apps" ||
		spec.Source.GitPath != "overlays/prod" ||
		spec.TargetNamespace != "prod" {
		t.Fatalf("unexpected parsed Kustomization spec: %+v", spec)
	}
	if spec.Kustomize == nil || spec.Kustomize.NamePrefix != "prod-" ||
		spec.Kustomize.CommonLabels["tier"] != "web" ||
		len(spec.Kustomize.Images) != 1 || spec.Kustomize.Images[0].NewTag != "v1.2.3" {
		t.Fatalf("unexpected parsed Kustomize options: %+v", spec.Kustomize)
	}
	assertParseDiagCode(t, parsed.Diagnostics, "FLUX_KUSTOMIZATION_UNMAPPED_FIELDS")

	// HelmRelease + companion flux-kustomization.yaml wrapper must skip the wrapper.
	wrapperFiles := []ir.InputFile{
		{
			Path: "ocirepository.yaml",
			Content: []byte(`apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  url: oci://ghcr.io/stefanprodan/charts/podinfo
  ref:
    tag: 6.17.0
`),
		},
		{
			Path: "helmrelease.yaml",
			Content: []byte(`apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  chartRef:
    kind: OCIRepository
    name: podinfo
`),
		},
		{
			Path: "flux-kustomization.yaml",
			Content: []byte(`apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  path: ./deploy/podinfo
  prune: true
  sourceRef:
    kind: GitRepository
    name: flux-system
`),
		},
	}

	wrapperParsed, err := adapter.Parse(wrapperFiles)
	if err != nil {
		t.Fatalf("Parse HelmRelease + wrapper Kustomization error: %v", err)
	}
	if len(wrapperParsed.Specs) != 1 || wrapperParsed.Specs[0].EffectiveWorkloadKind() != ir.WorkloadHelm {
		t.Fatalf("expected wrapper Kustomization to be skipped cleanly, got %+v", wrapperParsed.Specs)
	}
	assertParseDiagCode(t, wrapperParsed.Diagnostics, "FLUX_WRAPPER_KUSTOMIZATION_SKIPPED")
}

func assertParseDiagCode(t *testing.T, diags ir.Diagnostics, code string) {
	t.Helper()
	for _, d := range diags {
		if d.Code == code {
			return
		}
	}
	t.Fatalf("expected diagnostic %q in %+v", code, diags)
}
