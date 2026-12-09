package formats_test

import (
	"reflect"
	"strings"
	"testing"

	"sextant/internal/formats"
	"sextant/internal/ir"
	"sextant/internal/validate"
)

func toInputFiles(files []ir.GeneratedFile) []ir.InputFile {
	out := make([]ir.InputFile, len(files))
	for i, f := range files {
		out[i] = ir.InputFile{Path: f.Path, Content: []byte(f.Content)}
	}
	return out
}

func TestCrossFormatTranslationMatrix(t *testing.T) {
	reg := formats.NewDefaultRegistry()
	val := validate.Default()

	allFormats := []ir.Format{
		ir.FormatFlux,
		ir.FormatArgo,
		ir.FormatFleetBundle,
		ir.FormatFleetHelmOp,
	}

	seeds := []struct {
		name string
		spec *ir.DeploymentSpec
	}{
		{
			name: "http-helm",
			spec: &ir.DeploymentSpec{
				Name:            "ingress-nginx",
				TargetNamespace: "ingress-nginx",
				Source: ir.ChartSource{
					Kind:    ir.SourceHelmRepo,
					RepoURL: "https://kubernetes.github.io/ingress-nginx",
					Chart:   "ingress-nginx",
					Version: "4.12.0",
				},
				Values: map[string]any{
					"controller": map[string]any{"replicaCount": 2},
				},
				Sync: ir.ProductionSyncPolicy(),
			},
		},
		{
			name: "oci-helm",
			spec: &ir.DeploymentSpec{
				Name:            "podinfo",
				TargetNamespace: "podinfo",
				Source: ir.ChartSource{
					Kind:           ir.SourceOCI,
					Registry:       "ghcr.io",
					RepositoryPath: "stefanprodan/charts",
					Chart:          "podinfo",
					Version:        "6.17.0",
				},
				Values: map[string]any{
					"replicaCount": 3,
				},
				Sync: ir.ProductionSyncPolicy(),
			},
		},
	}

	for _, seed := range seeds {
		for _, fromFmt := range allFormats {
			fromAdapter, err := reg.Get(fromFmt)
			if err != nil {
				t.Fatal(err)
			}
			renderedSource, err := fromAdapter.Render(seed.spec, ir.RenderOptions{
				FleetIncludeGitRepo:     fromFmt == ir.FormatFleetBundle,
				FleetGitRepoURL:         "https://github.com/org/bundles",
				FleetSeparateValuesFile: fromFmt == ir.FormatFleetBundle,
				FleetDefaultAllClusters: fromFmt == ir.FormatFleetHelmOp,
			})
			if err != nil {
				t.Fatalf("seed render %s/%s error: %v", seed.name, fromFmt, err)
			}
			inputs := toInputFiles(renderedSource.Files)

			detected := reg.Detect(inputs)
			if len(detected) != 1 || detected[0] != fromFmt {
				t.Fatalf("auto-detect for %s/%s got %v, want [%s]", seed.name, fromFmt, detected, fromFmt)
			}

			parsed, err := reg.ParseAuto(inputs, "")
			if err != nil {
				t.Fatalf("ParseAuto %s/%s error: %v", seed.name, fromFmt, err)
			}
			if len(parsed.Specs) != 1 {
				t.Fatalf("expected 1 spec for %s/%s, got %d", seed.name, fromFmt, len(parsed.Specs))
			}

			for _, toFmt := range allFormats {
				t.Run(seed.name+"/"+string(fromFmt)+"-to-"+string(toFmt), func(t *testing.T) {
					toAdapter, err := reg.Get(toFmt)
					if err != nil {
						t.Fatal(err)
					}
					out, err := toAdapter.Render(parsed.Specs[0], ir.RenderOptions{
						FleetDefaultAllClusters: toFmt == ir.FormatFleetHelmOp,
					})
					if err != nil {
						t.Fatalf("convert %s -> %s render error: %v", fromFmt, toFmt, err)
					}
					if errs := val.ValidateResult(out); len(errs) > 0 {
						t.Fatalf("CRD validation failed for %s -> %s: %v", fromFmt, toFmt, errs)
					}

					// Round-trip re-parse check on target output to verify canonical fields survived intact.
					reParsed, err := reg.ParseAuto(toInputFiles(out.Files), "")
					if err != nil {
						t.Fatalf("re-parse %s output error: %v", toFmt, err)
					}
					got := reParsed.Specs[0]
					if got.Name != seed.spec.Name ||
						got.TargetNamespace != seed.spec.TargetNamespace ||
						got.Source.Kind != seed.spec.Source.Kind ||
						got.Source.Chart != seed.spec.Source.Chart ||
						got.Source.Version != seed.spec.Source.Version ||
						!got.Sync.SelfHeal {
						t.Fatalf("canonical fields drifted across %s -> %s: got=%+v", fromFmt, toFmt, got)
					}
					if !reflect.DeepEqual(got.Values, seed.spec.Values) {
						t.Fatalf("values drifted across %s -> %s: got=%#v want=%#v", fromFmt, toFmt, got.Values, seed.spec.Values)
					}
				})
			}
		}
	}
}

func TestFluxToArgoLossyDiagnostics(t *testing.T) {
	reg := formats.NewDefaultRegistry()
	fluxAdapter, _ := reg.Get(ir.FormatFlux)
	argoAdapter, _ := reg.Get(ir.FormatArgo)

	seed := &ir.DeploymentSpec{
		Name:            "podinfo",
		TargetNamespace: "podinfo",
		Source: ir.ChartSource{
			Kind:           ir.SourceOCI,
			Registry:       "ghcr.io",
			RepositoryPath: "stefanprodan/charts",
			Chart:          "podinfo",
			Version:        "6.17.0",
		},
		ValuesFrom: []ir.ValuesFromRef{
			{Kind: "ConfigMap", Name: "extra-cfg", ValuesKey: "values.yaml"},
		},
		Sync: ir.ProductionSyncPolicy(),
	}
	rendered, err := fluxAdapter.Render(seed, ir.RenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := reg.ParseAuto(toInputFiles(rendered.Files), "")
	if err != nil {
		t.Fatal(err)
	}
	argoOut, err := argoAdapter.Render(parsed.Specs[0], ir.RenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	foundLossy := false
	for _, d := range argoOut.Diagnostics {
		if d.Code == "ARGO_VALUES_FROM_UNSUPPORTED" && d.Severity == ir.SeverityLossy {
			foundLossy = true
			break
		}
	}
	if !foundLossy {
		t.Fatalf("expected lossy ARGO_VALUES_FROM_UNSUPPORTED diagnostic, got %+v", argoOut.Diagnostics)
	}
}

func TestNonHelmCrossFormatMatrix(t *testing.T) {
	reg := formats.NewDefaultRegistry()
	val := validate.Default()

	nonHelmFormats := []ir.Format{
		ir.FormatFlux,
		ir.FormatArgo,
		ir.FormatFleetBundle,
	}

	seeds := []struct {
		name string
		spec *ir.DeploymentSpec
	}{
		{
			name: "kustomize-git",
			spec: &ir.DeploymentSpec{
				Name:            "demo-app",
				WorkloadKind:    ir.WorkloadKustomize,
				TargetNamespace: "prod",
				Source: ir.ChartSource{
					Kind:    ir.SourceGit,
					RepoURL: "https://github.com/org/apps",
					GitRef:  "main",
					GitPath: "overlays/prod",
				},
				Kustomize: &ir.KustomizeOptions{
					NamePrefix:   "prod-",
					CommonLabels: map[string]string{"env": "prod"},
					Images: []ir.KustomizeImage{
						{Name: "ghcr.io/org/app", NewTag: "v2.0.0"},
					},
				},
				Sync: ir.ProductionSyncPolicy(),
			},
		},
		{
			name: "raw-yaml-git",
			spec: &ir.DeploymentSpec{
				Name:            "raw-manifests",
				WorkloadKind:    ir.WorkloadRawYAML,
				TargetNamespace: "infra",
				Source: ir.ChartSource{
					Kind:    ir.SourceGit,
					RepoURL: "https://github.com/org/infra",
					GitRef:  "main",
					GitPath: "manifests/base",
				},
				RawYAML: &ir.RawYAMLOptions{Recurse: true},
				Sync:    ir.MinimalSyncPolicy(),
			},
		},
	}

	for _, seed := range seeds {
		for _, fromFmt := range nonHelmFormats {
			fromAdapter, err := reg.Get(fromFmt)
			if err != nil {
				t.Fatal(err)
			}
			renderedSource, err := fromAdapter.Render(seed.spec, ir.RenderOptions{
				FleetIncludeGitRepo: fromFmt == ir.FormatFleetBundle,
				FleetGitBranch:      "main",
			})
			if err != nil {
				t.Fatalf("seed render %s/%s error: %v", seed.name, fromFmt, err)
			}
			inputs := toInputFiles(renderedSource.Files)

			detected := reg.Detect(inputs)
			if len(detected) != 1 || detected[0] != fromFmt {
				t.Fatalf("auto-detect for %s/%s got %v, want [%s]", seed.name, fromFmt, detected, fromFmt)
			}

			parsed, err := reg.ParseAuto(inputs, "")
			if err != nil {
				t.Fatalf("ParseAuto %s/%s error: %v", seed.name, fromFmt, err)
			}
			if len(parsed.Specs) != 1 {
				t.Fatalf("expected 1 spec for %s/%s, got %d", seed.name, fromFmt, len(parsed.Specs))
			}

			for _, toFmt := range nonHelmFormats {
				t.Run(seed.name+"/"+string(fromFmt)+"-to-"+string(toFmt), func(t *testing.T) {
					toAdapter, err := reg.Get(toFmt)
					if err != nil {
						t.Fatal(err)
					}
					out, err := toAdapter.Render(parsed.Specs[0], ir.RenderOptions{
						FleetIncludeGitRepo: toFmt == ir.FormatFleetBundle,
					})
					if err != nil {
						t.Fatalf("convert %s -> %s render error: %v", fromFmt, toFmt, err)
					}
					if errs := val.ValidateResult(out); len(errs) > 0 {
						t.Fatalf("CRD validation failed for %s -> %s: %v", fromFmt, toFmt, errs)
					}

					reParsed, err := reg.ParseAuto(toInputFiles(out.Files), "")
					if err != nil {
						t.Fatalf("re-parse %s output error: %v", toFmt, err)
					}
					got := reParsed.Specs[0]
					if got.EffectiveWorkloadKind() == ir.WorkloadHelm {
						t.Fatalf("expected non-Helm workload across %s -> %s, got %q", fromFmt, toFmt, got.EffectiveWorkloadKind())
					}
					if seed.spec.WorkloadKind == ir.WorkloadKustomize && fromFmt != ir.FormatFleetBundle && toFmt == ir.FormatFlux && got.EffectiveWorkloadKind() != ir.WorkloadKustomize {
						t.Fatalf("workloadKind drifted across %s -> %s: got=%q want=%q", fromFmt, toFmt, got.EffectiveWorkloadKind(), ir.WorkloadKustomize)
					}
					if seed.spec.WorkloadKind == ir.WorkloadRawYAML && fromFmt != ir.FormatFlux && toFmt != ir.FormatFlux && got.EffectiveWorkloadKind() != ir.WorkloadRawYAML {
						t.Fatalf("workloadKind drifted across %s -> %s: got=%q want=%q", fromFmt, toFmt, got.EffectiveWorkloadKind(), ir.WorkloadRawYAML)
					}
					if got.Name != seed.spec.Name ||
						got.TargetNamespace != seed.spec.TargetNamespace ||
						got.Source.Kind != ir.SourceGit ||
						got.Source.RepoURL != seed.spec.Source.RepoURL ||
						got.Source.GitPath != seed.spec.Source.GitPath {
						t.Fatalf("canonical fields drifted across %s -> %s: got=%+v", fromFmt, toFmt, got)
					}
					if seed.spec.WorkloadKind == ir.WorkloadKustomize && fromFmt != ir.FormatFleetBundle && toFmt != ir.FormatFleetBundle {
						if got.Kustomize == nil || got.Kustomize.NamePrefix != "prod-" ||
							len(got.Kustomize.Images) != 1 || got.Kustomize.Images[0].NewTag != "v2.0.0" ||
							got.Kustomize.CommonLabels["env"] != "prod" {
							t.Fatalf("kustomize options drifted across %s -> %s: got=%+v", fromFmt, toFmt, got.Kustomize)
						}
					}
				})
			}
		}
	}

	helmOp, err := reg.Get(ir.FormatFleetHelmOp)
	if err != nil {
		t.Fatal(err)
	}
	res, err := helmOp.Render(seeds[0].spec, ir.RenderOptions{})
	if err == nil || !res.Diagnostics.HasErrors() {
		t.Fatalf("expected Fleet HelmOp to reject non-Helm Kustomize workload, got err=%v", err)
	}
	foundCode := false
	for _, d := range res.Diagnostics {
		if d.Code == "HELMOP_NON_HELM_UNSUPPORTED" {
			foundCode = true
			break
		}
	}
	if !foundCode {
		t.Fatalf("expected HELMOP_NON_HELM_UNSUPPORTED diagnostic, got %+v", res.Diagnostics)
	}
}

func TestHardAppExistingYAMLTranslations(t *testing.T) {
	reg := formats.NewDefaultRegistry()
	val := validate.Default()

	hasDiag := func(diags ir.Diagnostics, code string) bool {
		for _, d := range diags {
			if d.Code == code {
				return true
			}
		}
		return false
	}

	t.Run("argo-cert-manager-jqPathExpressions", func(t *testing.T) {
		input := []ir.InputFile{{
			Path: "application.yaml",
			Content: []byte(`apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: cert-manager
  namespace: argocd
spec:
  project: infrastructure
  source:
    repoURL: https://charts.jetstack.io
    chart: cert-manager
    targetRevision: v1.21.3
    helm:
      releaseName: cert-manager
      values: |
        crds:
          enabled: true
        replicaCount: 1
      parameters:
        - name: prometheus.enabled
          value: "false"
  destination:
    server: https://kubernetes.default.svc
    namespace: cert-manager
  ignoreDifferences:
    - group: admissionregistration.k8s.io
      kind: ValidatingWebhookConfiguration
      jqPathExpressions:
        - .webhooks[].clientConfig.caBundle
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
      limit: 5
`),
		}}

		parsed, err := reg.ParseAuto(input, "")
		if err != nil {
			t.Fatalf("ParseAuto failed: %v", err)
		}
		spec := parsed.Specs[0]
		if len(spec.IgnoreDifferences) != 1 || len(spec.IgnoreDifferences[0].JQPathExpressions) != 1 {
			t.Fatalf("expected jqPathExpressions preserved in IR, got %+v", spec.IgnoreDifferences)
		}

		// Argo roundtrip preserves jqPathExpressions.
		argoAdapter, _ := reg.Get(ir.FormatArgo)
		argoOut, err := argoAdapter.Render(spec, ir.RenderOptions{})
		if err != nil {
			t.Fatalf("argo render: %v", err)
		}
		if errs := val.ValidateResult(argoOut); len(errs) > 0 {
			t.Fatalf("argo validation: %v", errs)
		}
		if !strings.Contains(argoOut.Files[0].Content, "jqPathExpressions:") {
			t.Fatalf("expected jqPathExpressions in Argo output:\n%s", argoOut.Files[0].Content)
		}

		// Flux emits lossy diagnostic for jqPathExpressions and preserves SSA + CRD policy.
		fluxAdapter, _ := reg.Get(ir.FormatFlux)
		fluxOut, err := fluxAdapter.Render(spec, ir.RenderOptions{})
		if err != nil {
			t.Fatalf("flux render: %v", err)
		}
		if errs := val.ValidateResult(fluxOut); len(errs) > 0 {
			t.Fatalf("flux validation: %v", errs)
		}
		if !hasDiag(fluxOut.Diagnostics, "FLUX_DRIFT_IGNORE_UNSUPPORTED_MATCHER") {
			t.Fatalf("expected FLUX_DRIFT_IGNORE_UNSUPPORTED_MATCHER diagnostic, got %+v", fluxOut.Diagnostics)
		}

		// Fleet & Fleet HelmOp emit lossy diagnostic and omit empty comparePatches.
		for _, target := range []ir.Format{ir.FormatFleetBundle, ir.FormatFleetHelmOp} {
			adapter, _ := reg.Get(target)
			out, err := adapter.Render(spec, ir.RenderOptions{FleetDefaultAllClusters: target == ir.FormatFleetHelmOp})
			if err != nil {
				t.Fatalf("%s render: %v", target, err)
			}
			if errs := val.ValidateResult(out); len(errs) > 0 {
				t.Fatalf("%s validation: %v", target, errs)
			}
			if !hasDiag(out.Diagnostics, "FLEET_DIFF_UNSUPPORTED_MATCHER") {
				t.Fatalf("expected FLEET_DIFF_UNSUPPORTED_MATCHER for %s, got %+v", target, out.Diagnostics)
			}
			if strings.Contains(out.Files[0].Content, "comparePatches:") {
				t.Fatalf("did not expect empty comparePatches in %s output:\n%s", target, out.Files[0].Content)
			}
		}
	})

	t.Run("flux-kube-prometheus-stack-ssa-and-crds", func(t *testing.T) {
		input := []ir.InputFile{{
			Path: "kps.yaml",
			Content: []byte(`apiVersion: source.toolkit.fluxcd.io/v1
kind: HelmRepository
metadata:
  name: prometheus-community
  namespace: flux-system
spec:
  interval: 1h
  url: https://prometheus-community.github.io/helm-charts
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: kube-prometheus-stack
  namespace: flux-system
spec:
  interval: 15m
  timeout: 10m
  releaseName: kube-prometheus-stack
  targetNamespace: monitoring
  dependsOn:
    - name: cert-manager
      namespace: flux-system
  chart:
    spec:
      chart: kube-prometheus-stack
      version: 94.6.0
      sourceRef:
        kind: HelmRepository
        name: prometheus-community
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
  valuesFrom:
    - kind: Secret
      name: grafana-admin-credentials
      valuesKey: values.yaml
  values:
    grafana:
      enabled: true
`),
		}}

		parsed, err := reg.ParseAuto(input, "")
		if err != nil {
			t.Fatalf("ParseAuto failed: %v", err)
		}
		spec := parsed.Specs[0]

		argoAdapter, _ := reg.Get(ir.FormatArgo)
		argoOut, err := argoAdapter.Render(spec, ir.RenderOptions{})
		if err != nil {
			t.Fatalf("argo render: %v", err)
		}
		if errs := val.ValidateResult(argoOut); len(errs) > 0 {
			t.Fatalf("argo validation: %v", errs)
		}
		if !strings.Contains(argoOut.Files[0].Content, "ServerSideApply=true") ||
			!strings.Contains(argoOut.Files[0].Content, "Replace=true") {
			t.Fatalf("expected ServerSideApply=true and Replace=true for huge CRDs:\n%s", argoOut.Files[0].Content)
		}
		if !hasDiag(argoOut.Diagnostics, "ARGO_VALUES_FROM_UNSUPPORTED") {
			t.Fatalf("expected ARGO_VALUES_FROM_UNSUPPORTED diagnostic, got %+v", argoOut.Diagnostics)
		}
	})

	t.Run("fleet-external-secrets-sibling-values-and-comparePatches", func(t *testing.T) {
		input := []ir.InputFile{
			{
				Path: "values.yaml",
				Content: []byte("installCRDs: true\nreplicaCount: 1\n"),
			},
			{
				Path: "fleet.yaml",
				Content: []byte(`name: external-secrets
defaultNamespace: external-secrets
createNamespace: true
helm:
  releaseName: external-secrets
  repo: https://charts.external-secrets.io
  chart: external-secrets
  version: 2.15.0
  valuesFiles:
    - values.yaml
  timeoutSeconds: 300
correctDrift:
  enabled: true
diff:
  comparePatches:
    - apiVersion: admissionregistration.k8s.io/v1
      kind: ValidatingWebhookConfiguration
      name: secretstore-validate
      jsonPointers:
        - /webhooks/0/clientConfig/caBundle
`),
			},
		}

		parsed, err := reg.ParseAuto(input, "")
		if err != nil {
			t.Fatalf("ParseAuto failed: %v", err)
		}
		spec := parsed.Specs[0]

		for _, target := range []ir.Format{ir.FormatFlux, ir.FormatArgo, ir.FormatFleetHelmOp} {
			adapter, _ := reg.Get(target)
			out, err := adapter.Render(spec, ir.RenderOptions{FleetDefaultAllClusters: target == ir.FormatFleetHelmOp})
			if err != nil {
				t.Fatalf("%s render: %v", target, err)
			}
			if errs := val.ValidateResult(out); len(errs) > 0 {
				t.Fatalf("%s validation: %v", target, errs)
			}
			joined := ""
			for _, f := range out.Files {
				joined += f.Content + "\n"
			}
			if !strings.Contains(joined, "/webhooks/0/clientConfig/caBundle") || !strings.Contains(joined, "installCRDs: true") {
				t.Fatalf("expected jsonPointer and inlined values in %s output:\n%s", target, joined)
			}
			if target == ir.FormatArgo && !strings.Contains(joined, "ServerSideApply=true") {
				t.Fatalf("expected ServerSideApply=true when converting Fleet bundle with large CRDs to Argo CD:\n%s", joined)
			}
			if target == ir.FormatFlux && !strings.Contains(joined, "serverSideApply: true") {
				t.Fatalf("expected serverSideApply: true when converting Fleet bundle to Flux:\n%s", joined)
			}
		}
	})
}
