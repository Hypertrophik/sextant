package argo_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sextant/internal/formats/argo"
	"sextant/internal/ir"
	"sextant/internal/validate"
)

var updateGolden = flag.Bool("update", false, "update golden test files")

func TestRenderArgo(t *testing.T) {
	adapter := argo.New()

	tests := []struct {
		name          string
		spec          *ir.DeploymentSpec
		opts          ir.RenderOptions
		wantDiagCodes []string
	}{
		{
			name: "http-helm-ingress-nginx",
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
					"controller": map[string]any{
						"replicaCount": 2,
					},
				},
				Sync: ir.ProductionSyncPolicy(),
			},
		},
		{
			name: "oci-podinfo",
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
					"replicaCount": 2,
				},
				ValuesFrom: []ir.ValuesFromRef{
					{Kind: "ConfigMap", Name: "extra-values"},
				},
				DependsOn: []ir.Dependency{
					{Name: "ingress-nginx"},
				},
				IgnoreDifferences: []ir.IgnoreRule{
					{Group: "apps", Kind: "Deployment", JSONPointers: []string{"/spec/replicas"}},
				},
				Sync: ir.ProductionSyncPolicy(),
			},
			wantDiagCodes: []string{"ARGO_OCI_SCHEME_OMITTED", "ARGO_VALUES_FROM_UNSUPPORTED", "ARGO_DEPENDS_ON_SYNC_WAVE"},
		},
		{
			name: "multi-source-values",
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
				ValuesFiles: []string{"envs/prod/values.yaml"},
				Sync:        ir.MinimalSyncPolicy(),
			},
			opts: ir.RenderOptions{
				ArgoValuesGitRepo: "https://github.com/org/gitops-config",
				ArgoValuesGitRef:  "main",
			},
		},
		{
			name: "applicationset-targets",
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
				Targets: []ir.TargetOverride{
					{Name: "staging", ClusterName: "staging-cluster", Namespace: "podinfo-staging"},
					{Name: "prod", ClusterName: "prod-cluster", Namespace: "podinfo-prod"},
				},
				Sync: ir.ProductionSyncPolicy(),
			},
			wantDiagCodes: []string{"ARGO_APPLICATIONSET_GENERATED"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := adapter.Render(tc.spec, tc.opts)
			if err != nil {
				t.Fatalf("Render() error: %v", err)
			}
			if valErrs := validate.Default().ValidateResult(res); len(valErrs) > 0 {
				t.Fatalf("schema validation failed: %v", valErrs)
			}
			for _, code := range tc.wantDiagCodes {
				assertDiagCode(t, res.Diagnostics, code)
			}
			assertGolden(t, filepath.Join("..", "..", "..", "testdata", "golden", "argocd", tc.name), res.Files)
		})
	}
}

func assertDiagCode(t *testing.T, diags ir.Diagnostics, code string) {
	t.Helper()
	for _, d := range diags {
		if d.Code == code {
			return
		}
	}
	t.Fatalf("expected diagnostic code %q in %+v", code, diags)
}

func TestRenderArgoRepoSecretForOCI(t *testing.T) {
	adapter := argo.New()
	spec := &ir.DeploymentSpec{
		Name:            "podinfo",
		TargetNamespace: "podinfo",
		Source: ir.ChartSource{
			Kind:           ir.SourceOCI,
			Registry:       "ghcr.io",
			RepositoryPath: "stefanprodan/charts",
			Chart:          "podinfo",
			Version:        "6.17.0",
		},
		Sync: ir.ProductionSyncPolicy(),
	}
	res, err := adapter.Render(spec, ir.RenderOptions{
		IncludeKustomization:  true,
		ArgoIncludeRepoSecret: true,
	})
	if err != nil {
		t.Fatalf("Render() error: %v", err)
	}
	if valErrs := validate.Default().ValidateResult(res); len(valErrs) > 0 {
		t.Fatalf("schema validation failed: %v", valErrs)
	}
	foundSecret := false
	for _, f := range res.Files {
		if f.Path == "repo-secret.yaml" {
			foundSecret = true
		}
	}
	if !foundSecret {
		t.Fatalf("expected repo-secret.yaml in rendered files")
	}
	assertDiagCode(t, res.Diagnostics, "ARGO_REPO_SECRET_EMITTED")
}

func TestRenderArgoDefaultsUnpinnedHelmTargetRevision(t *testing.T) {
	adapter := argo.New()
	spec := &ir.DeploymentSpec{
		Name:            "cnpg",
		TargetNamespace: "cnpg-system",
		Source: ir.ChartSource{
			Kind:    ir.SourceHelmRepo,
			RepoURL: "https://cloudnative-pg.github.io/charts",
			Chart:   "cloudnative-pg",
		},
		Sync: ir.ProductionSyncPolicy(),
	}
	res, err := adapter.Render(spec, ir.RenderOptions{})
	if err != nil {
		t.Fatalf("Render() error: %v", err)
	}
	if valErrs := validate.Default().ValidateResult(res); len(valErrs) > 0 {
		t.Fatalf("schema validation failed: %v", valErrs)
	}
	if !strings.Contains(res.Files[0].Content, `targetRevision: '*'`) && !strings.Contains(res.Files[0].Content, `targetRevision: "*"`) {
		t.Fatalf("expected wildcard targetRevision for unpinned Helm chart:\n%s", res.Files[0].Content)
	}
	assertDiagCode(t, res.Diagnostics, "ARGO_HELM_DEFAULT_REVISION")
}

func assertGolden(t *testing.T, dir string, files []ir.GeneratedFile) {
	t.Helper()
	if *updateGolden {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if err := os.WriteFile(filepath.Join(dir, f.Path), []byte(f.Content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	for _, f := range files {
		want, err := os.ReadFile(filepath.Join(dir, f.Path))
		if err != nil {
			t.Fatalf("read golden file %s: %v (run with -update to generate)", f.Path, err)
		}
		if string(want) != f.Content {
			t.Fatalf("golden mismatch for %s:\n--- got ---\n%s\n--- want ---\n%s", f.Path, f.Content, string(want))
		}
	}
}
