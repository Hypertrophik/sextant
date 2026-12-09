package fleet_test

import (
	"testing"

	"sextant/internal/formats/fleet"
	"sextant/internal/ir"
)

func TestDetectAndParseFleetBundleAndSiblingValues(t *testing.T) {
	adapter := fleet.NewBundleAdapter()
	files := []ir.InputFile{
		{
			Path:    "values.yaml",
			Content: []byte("replicaCount: 2\nservice:\n  type: ClusterIP\n"),
		},
		{
			Path: "fleet.yaml",
			Content: []byte(`name: podinfo
defaultNamespace: podinfo
createNamespace: true
helm:
  releaseName: podinfo
  chart: oci://ghcr.io/stefanprodan/charts/podinfo
  version: 6.17.0
  valuesFiles:
    - values.yaml
  values:
    replicaCount: 4
  timeoutSeconds: 300
  valuesFrom:
    - configMapKeyRef:
        name: podinfo-cfg
        key: extra.yaml
        namespace: podinfo
correctDrift:
  enabled: true
dependsOn:
  - name: ingress-nginx
diff:
  comparePatches:
    - apiVersion: apps/v1
      kind: Deployment
      jsonPointers:
        - /spec/replicas
targetCustomizations:
  - name: prod
    clusterSelector:
      matchLabels:
        env: prod
`),
		},
		{
			Path: "gitrepo.yaml",
			Content: []byte(`apiVersion: fleet.cattle.io/v1alpha1
kind: GitRepo
metadata:
  name: podinfo
  namespace: fleet-default
spec:
  repo: https://github.com/org/fleet-bundles
  branch: main
  pollingInterval: 5m
  helmSecretName: oci-creds
`),
		},
	}

	if !adapter.Detect(files) {
		t.Fatalf("expected BundleAdapter.Detect true")
	}
	if fleet.NewHelmOpAdapter().Detect(files) {
		t.Fatalf("expected HelmOpAdapter.Detect false for bundle directory")
	}

	parsed, err := adapter.Parse(files)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	spec := parsed.Specs[0]
	if spec.Source.Kind != ir.SourceOCI || spec.Source.FullOCIURL() != "oci://ghcr.io/stefanprodan/charts/podinfo" ||
		spec.Source.AuthSecretRef != "oci-creds" {
		t.Fatalf("unexpected Fleet OCI source: %+v", spec.Source)
	}
	if spec.Sync.Timeout != "5m" || spec.Sync.Interval != "5m" || !spec.Sync.SelfHeal || spec.ControllerNamespace != "" {
		t.Fatalf("unexpected sync/controllerNS: %+v", spec)
	}
	// Inline values override sibling values.yaml while preserving non-overridden keys.
	if spec.Values["replicaCount"] != 4 || spec.Values["service"].(map[string]any)["type"] != "ClusterIP" {
		t.Fatalf("unexpected merged values: %#v", spec.Values)
	}
	if len(spec.ValuesFiles) != 0 {
		t.Fatalf("expected inlined sibling values.yaml to be removed from ValuesFiles, got %v", spec.ValuesFiles)
	}
	if len(spec.ValuesFrom) != 1 || len(spec.DependsOn) != 1 || len(spec.IgnoreDifferences) != 1 || len(spec.Targets) != 1 {
		t.Fatalf("expected valuesFrom/dependsOn/ignoreDifferences/targets preserved: %+v", spec)
	}
}

func TestDetectAndParseFleetHelmOp(t *testing.T) {
	adapter := fleet.NewHelmOpAdapter()
	files := []ir.InputFile{{
		Path: "helmop.yaml",
		Content: []byte(`apiVersion: fleet.cattle.io/v1alpha1
kind: HelmOp
metadata:
  name: ingress-nginx
  namespace: fleet-default
spec:
  defaultNamespace: ingress-nginx
  createNamespace: true
  pollingInterval: 15m
  helmSecretName: helm-creds
  helm:
    repo: https://kubernetes.github.io/ingress-nginx
    chart: ingress-nginx
    version: 4.12.0
    atomic: true
    values:
      controller:
        replicaCount: 2
  targets:
    - name: all-clusters
      clusterSelector: {}
`),
	}}

	if !adapter.Detect(files) {
		t.Fatalf("expected HelmOpAdapter.Detect true")
	}
	parsed, err := adapter.Parse(files)
	if err != nil {
		t.Fatalf("Parse HelmOp error: %v", err)
	}
	spec := parsed.Specs[0]
	if spec.Source.Kind != ir.SourceHelmRepo || spec.Source.RepoURL != "https://kubernetes.github.io/ingress-nginx" ||
		spec.Sync.Interval != "15m" || !spec.Sync.Atomic {
		t.Fatalf("unexpected parsed HelmOp spec: %+v", spec)
	}
	if len(spec.Targets) != 1 || !spec.Targets[0].MatchAll {
		t.Fatalf("expected empty clusterSelector: {} to parse as MatchAll=true, got %+v", spec.Targets)
	}
}

func TestDetectAndParseFleetNonHelmKustomizeRawAndGitRepo(t *testing.T) {
	adapter := fleet.NewBundleAdapter()

	kustFiles := []ir.InputFile{
		{
			Path: "fleet.yaml",
			Content: []byte(`name: web
defaultNamespace: web
kustomize:
  dir: overlays/prod
`),
		},
		{
			Path: "gitrepo.yaml",
			Content: []byte(`apiVersion: fleet.cattle.io/v1alpha1
kind: GitRepo
metadata:
  name: web
  namespace: fleet-default
spec:
  repo: https://github.com/org/apps
  branch: main
  paths:
    - .
`),
		},
	}
	if !adapter.Detect(kustFiles) {
		t.Fatalf("expected Fleet BundleAdapter Detect true")
	}
	kustParsed, err := adapter.Parse(kustFiles)
	if err != nil {
		t.Fatalf("Parse Kustomize bundle error: %v", err)
	}
	if kustParsed.Specs[0].EffectiveWorkloadKind() != ir.WorkloadKustomize ||
		kustParsed.Specs[0].Source.GitPath != "overlays/prod" ||
		kustParsed.Specs[0].Source.RepoURL != "https://github.com/org/apps" {
		t.Fatalf("unexpected Kustomize bundle spec: %+v", kustParsed.Specs[0])
	}

	rawLocalFiles := []ir.InputFile{{
		Path: "fleet.yaml",
		Content: []byte(`name: raw-bundle
defaultNamespace: infra
yaml:
  overlays:
    - prod
`),
	}}
	rawParsed, err := adapter.Parse(rawLocalFiles)
	if err != nil {
		t.Fatalf("Parse raw-YAML fleet.yaml error: %v", err)
	}
	if rawParsed.Specs[0].EffectiveWorkloadKind() != ir.WorkloadRawYAML ||
		rawParsed.Specs[0].RawYAML == nil || len(rawParsed.Specs[0].RawYAML.Overlays) != 1 ||
		rawParsed.Specs[0].RawYAML.Overlays[0] != "prod" {
		t.Fatalf("unexpected raw-YAML bundle spec: %+v", rawParsed.Specs[0])
	}

	standaloneGitRepo := []ir.InputFile{{
		Path: "gitrepo.yaml",
		Content: []byte(`apiVersion: fleet.cattle.io/v1alpha1
kind: GitRepo
metadata:
  name: standalone
  namespace: fleet-default
spec:
  repo: https://github.com/org/infra
  branch: release
  paths:
    - manifests/base
  targetNamespace: infra
  correctDrift:
    enabled: true
`),
	}}
	if !adapter.Detect(standaloneGitRepo) {
		t.Fatalf("expected BundleAdapter.Detect true for standalone GitRepo")
	}
	grParsed, err := adapter.Parse(standaloneGitRepo)
	if err != nil {
		t.Fatalf("Parse standalone GitRepo error: %v", err)
	}
	if grParsed.Specs[0].EffectiveWorkloadKind() != ir.WorkloadRawYAML ||
		grParsed.Specs[0].Source.GitPath != "manifests/base" ||
		!grParsed.Specs[0].Sync.SelfHeal ||
		grParsed.Specs[0].TargetNamespace != "infra" {
		t.Fatalf("unexpected standalone GitRepo spec: %+v", grParsed.Specs[0])
	}

	gitHelmFiles := []ir.InputFile{
		{
			Path: "fleet.yaml",
			Content: []byte(`name: git-helm
defaultNamespace: apps
helm:
  releaseName: git-helm
  chart: .
`),
		},
		{
			Path: "gitrepo.yaml",
			Content: []byte(`apiVersion: fleet.cattle.io/v1alpha1
kind: GitRepo
metadata:
  name: git-helm
  namespace: fleet-default
spec:
  repo: https://github.com/org/charts
  branch: main
  paths:
    - helm-chart-app
`),
		},
	}
	gitHelmParsed, err := adapter.Parse(gitHelmFiles)
	if err != nil {
		t.Fatalf("Parse Git Helm bundle error: %v", err)
	}
	if gitHelmParsed.Specs[0].EffectiveWorkloadKind() != ir.WorkloadHelm ||
		gitHelmParsed.Specs[0].Source.Kind != ir.SourceGit ||
		gitHelmParsed.Specs[0].Source.GitPath != "helm-chart-app" {
		t.Fatalf("unexpected Git Helm bundle spec: %+v", gitHelmParsed.Specs[0])
	}
}
