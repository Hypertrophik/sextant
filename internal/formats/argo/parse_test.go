package argo_test

import (
	"testing"

	"sextant/internal/formats/argo"
	"sextant/internal/ir"
)

func TestDetectAndParseArgo(t *testing.T) {
	adapter := argo.New()

	files := []ir.InputFile{
		{
			Path: "repo-secret.yaml",
			Content: []byte(`apiVersion: v1
kind: Secret
metadata:
  name: my-oci-creds
  namespace: argocd
  labels:
    argocd.argoproj.io/secret-type: repository
stringData:
  type: helm
  url: ghcr.io/stefanprodan/charts
  enableOCI: "true"
`),
		},
		{
			Path: "application.yaml",
			Content: []byte(`apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: podinfo
  namespace: argocd
  annotations:
    argocd.argoproj.io/sync-wave: "2"
spec:
  project: default
  sources:
    - repoURL: ghcr.io/stefanprodan/charts
      chart: podinfo
      targetRevision: 6.17.0
      helm:
        releaseName: podinfo
        valueFiles:
          - $values/envs/prod/values.yaml
        values: |
          replicaCount: 1
          ui:
            color: red
        valuesObject:
          replicaCount: 2
        parameters:
          - name: ui.message
            value: hello
        skipCrds: true
    - repoURL: https://github.com/org/gitops-config
      targetRevision: main
      ref: values
  destination:
    server: https://kubernetes.default.svc
    namespace: podinfo
  syncPolicy:
    automated:
      prune: true
      selfHeal: true
    syncOptions:
      - CreateNamespace=true
      - ServerSideApply=true
    retry:
      limit: 4
`),
		},
	}

	if !adapter.Detect(files) {
		t.Fatalf("expected Argo Detect to return true")
	}

	parsed, err := adapter.Parse(files)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if len(parsed.Specs) != 1 {
		t.Fatalf("expected 1 spec, got %d", len(parsed.Specs))
	}
	spec := parsed.Specs[0]
	if spec.Source.Kind != ir.SourceOCI || spec.Source.FullOCIURL() != "oci://ghcr.io/stefanprodan/charts/podinfo" ||
		spec.Source.AuthSecretRef != "my-oci-creds" {
		t.Fatalf("unexpected OCI source: %+v", spec.Source)
	}
	if spec.ControllerNamespace != "" || spec.TargetNamespace != "podinfo" ||
		spec.Sync.CRDPolicy != ir.CRDPolicySkip || !spec.Sync.SelfHeal || spec.Sync.Retries != 4 {
		t.Fatalf("unexpected sync/metadata: %+v", spec)
	}
	if len(spec.ValuesFiles) != 1 || spec.ValuesFiles[0] != "envs/prod/values.yaml" {
		t.Fatalf("expected $values/ stripped from valueFiles, got %v", spec.ValuesFiles)
	}
	// Verify precedence: parameters > valuesObject > values
	if spec.Values["replicaCount"] != 2 {
		t.Fatalf("expected valuesObject to override values string, got %#v", spec.Values["replicaCount"])
	}
	uiMap := spec.Values["ui"].(map[string]any)
	if uiMap["color"] != "red" || uiMap["message"] != "hello" {
		t.Fatalf("unexpected merged ui values: %#v", uiMap)
	}
	assertDiagCode(t, parsed.Diagnostics, "ARGO_MULTISOURCE_NORMALIZED")
	assertDiagCode(t, parsed.Diagnostics, "ARGO_SYNC_WAVE_DETECTED")
}

func TestParseArgoApplicationSet(t *testing.T) {
	adapter := argo.New()
	files := []ir.InputFile{{
		Path: "appset.yaml",
		Content: []byte(`apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: ingress-nginx
  namespace: argocd
spec:
  generators:
    - list:
        elements:
          - name: dev
            cluster: dev-cluster
            namespace: ingress-dev
          - name: prod
            cluster: prod-cluster
            namespace: ingress-prod
  template:
    metadata:
      name: '{{name}}-ingress-nginx'
      namespace: argocd
    spec:
      project: default
      source:
        repoURL: https://kubernetes.github.io/ingress-nginx
        chart: ingress-nginx
        targetRevision: 4.12.0
      destination:
        name: '{{cluster}}'
        namespace: '{{namespace}}'
`),
	}}

	parsed, err := adapter.Parse(files)
	if err != nil {
		t.Fatalf("Parse ApplicationSet error: %v", err)
	}
	if len(parsed.Specs) != 1 || len(parsed.Specs[0].Targets) != 2 {
		t.Fatalf("expected 2 ApplicationSet targets, got %+v", parsed.Specs)
	}
	if parsed.Specs[0].Source.Kind != ir.SourceHelmRepo || parsed.Specs[0].Targets[1].ClusterName != "prod-cluster" {
		t.Fatalf("unexpected ApplicationSet parsed spec: %+v", parsed.Specs[0])
	}
}

func TestParseArgoNonHelmKustomizeDirectoryAndBareGit(t *testing.T) {
	adapter := argo.New()

	files := []ir.InputFile{
		{
			Path: "kust-app.yaml",
			Content: []byte(`apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: web-kust
  namespace: argocd
spec:
  project: default
  source:
    repoURL: https://github.com/org/apps
    path: overlays/prod
    targetRevision: main
    kustomize:
      namePrefix: prod-
      commonLabels:
        app: web
      images:
        - localhost:5000/org/web:v2
        - busybox=ghcr.io/mirror/busybox@sha256:deadbeef
      patches:
        - patch: "[]"
  destination:
    server: https://kubernetes.default.svc
    namespace: prod
`),
		},
		{
			Path: "dir-app.yaml",
			Content: []byte(`apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: raw-dir
spec:
  project: default
  source:
    repoURL: https://github.com/org/raw
    path: manifests
    targetRevision: HEAD
    directory:
      recurse: true
      include: "*.yaml"
  destination:
    server: https://kubernetes.default.svc
    namespace: raw
`),
		},
		{
			Path: "bare-git.yaml",
			Content: []byte(`apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: bare-git
spec:
  project: default
  source:
    repoURL: https://github.com/org/plain
    path: base
    targetRevision: main
  destination:
    server: https://kubernetes.default.svc
    namespace: plain
`),
		},
	}

	parsed, err := adapter.Parse(files)
	if err != nil {
		t.Fatalf("Parse non-Helm Argo Apps error: %v", err)
	}
	if len(parsed.Specs) != 3 {
		t.Fatalf("expected 3 specs, got %d", len(parsed.Specs))
	}

	kust := parsed.Specs[0]
	if kust.EffectiveWorkloadKind() != ir.WorkloadKustomize ||
		kust.Kustomize == nil || kust.Kustomize.NamePrefix != "prod-" ||
		kust.Kustomize.Images[0].Name != "localhost:5000/org/web" ||
		kust.Kustomize.Images[0].NewTag != "v2" ||
		kust.Kustomize.Images[1].NewName != "ghcr.io/mirror/busybox" ||
		kust.Kustomize.Images[1].Digest != "sha256:deadbeef" {
		t.Fatalf("unexpected Kustomize Argo parse: %+v", kust)
	}
	assertDiagCode(t, parsed.Diagnostics, "ARGO_KUSTOMIZE_UNMAPPED_FIELDS")

	dirSpec := parsed.Specs[1]
	if dirSpec.EffectiveWorkloadKind() != ir.WorkloadRawYAML ||
		dirSpec.RawYAML == nil || !dirSpec.RawYAML.Recurse || dirSpec.RawYAML.Include != "*.yaml" {
		t.Fatalf("unexpected directory Argo parse: %+v", dirSpec)
	}

	bareSpec := parsed.Specs[2]
	if bareSpec.EffectiveWorkloadKind() != ir.WorkloadRawYAML || bareSpec.Source.Kind != ir.SourceGit {
		t.Fatalf("unexpected bare Git Argo parse: %+v", bareSpec)
	}
	assertDiagCode(t, parsed.Diagnostics, "ARGO_GIT_PATH_INFERRED_YAML")
}
