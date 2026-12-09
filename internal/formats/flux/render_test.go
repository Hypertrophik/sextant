package flux_test

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"sextant/internal/formats/flux"
	"sextant/internal/ir"
	"sextant/internal/validate"
)

var updateGolden = flag.Bool("update", false, "update golden test files")

func TestRenderFlux(t *testing.T) {
	adapter := flux.New()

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
			opts: ir.RenderOptions{
				IncludeNamespace:     true,
				IncludeKustomization: true,
			},
		},
		{
			name: "oci-podinfo-semver",
			spec: &ir.DeploymentSpec{
				Name:            "podinfo",
				TargetNamespace: "podinfo",
				Source: ir.ChartSource{
					Kind:           ir.SourceOCI,
					Registry:       "ghcr.io",
					RepositoryPath: "stefanprodan/charts",
					Chart:          "podinfo",
					Version:        ">=6.15.0 <7.0.0",
					AuthSecretRef:  "ghcr-creds",
				},
				Values: map[string]any{
					"replicaCount": 3,
				},
				ValuesFrom: []ir.ValuesFromRef{
					{Kind: "ConfigMap", Name: "podinfo-config", ValuesKey: "values.yaml"},
				},
				DependsOn: []ir.Dependency{
					{Name: "ingress-nginx"},
				},
				IgnoreDifferences: []ir.IgnoreRule{
					{Group: "apps", Version: "v1", Kind: "Deployment", JSONPointers: []string{"/spec/replicas"}},
				},
				Sync: ir.ProductionSyncPolicy(),
			},
			wantDiagCodes: []string{"AUTH_SECRET_REF"},
		},
		{
			name: "oci-legacy-helmrepo",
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
				Sync: ir.MinimalSyncPolicy(),
			},
			opts: ir.RenderOptions{FluxUseLegacyHelmRepo: true},
		},
		{
			name: "git-source",
			spec: &ir.DeploymentSpec{
				Name:            "my-app",
				TargetNamespace: "apps",
				Source: ir.ChartSource{
					Kind:    ir.SourceGit,
					RepoURL: "https://github.com/org/charts",
					GitRef:  "main",
					GitPath: "./charts/my-app",
				},
				ValuesFiles: []string{"values-prod.yaml"},
				Sync:        ir.MinimalSyncPolicy(),
			},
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
			assertGolden(t, filepath.Join("..", "..", "..", "testdata", "golden", "flux", tc.name), res.Files)
		})
	}
}

func TestRenderFluxErrorsAndLossyDiagnostics(t *testing.T) {
	adapter := flux.New()

	localSpec := &ir.DeploymentSpec{
		Name:   "local-app",
		Source: ir.ChartSource{Kind: ir.SourceLocal, LocalPath: "./chart"},
		Sync:   ir.MinimalSyncPolicy(),
	}
	res, err := adapter.Render(localSpec, ir.RenderOptions{})
	if err == nil || !res.Diagnostics.HasErrors() {
		t.Fatalf("expected error diagnostic for local source, got err=%v", err)
	}

	ociValuesFilesSpec := &ir.DeploymentSpec{
		Name: "podinfo",
		Source: ir.ChartSource{
			Kind:           ir.SourceOCI,
			Registry:       "ghcr.io",
			RepositoryPath: "stefanprodan/charts",
			Chart:          "podinfo",
			Version:        "6.17.0",
		},
		ValuesFiles: []string{"prod.yaml"},
		Targets: []ir.TargetOverride{
			{Name: "eu-west", ClusterName: "eu-west-1"},
		},
		Sync: ir.MinimalSyncPolicy(),
	}
	res, err = adapter.Render(ociValuesFilesSpec, ir.RenderOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertDiagCode(t, res.Diagnostics, "FLUX_OCI_VALUES_FILES")
	assertDiagCode(t, res.Diagnostics, "FLUX_MULTI_TARGET_MANUAL")
}

func TestRenderFluxIncludeFluxKustomization(t *testing.T) {
	adapter := flux.New()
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
		IncludeKustomization:         true,
		FluxIncludeFluxKustomization: true,
		FluxKustomizationPath:        "./deploy/podinfo",
		FluxGitSourceName:            "flux-system",
	})
	if err != nil {
		t.Fatalf("Render() error: %v", err)
	}
	if valErrs := validate.Default().ValidateResult(res); len(valErrs) > 0 {
		t.Fatalf("schema validation failed: %v", valErrs)
	}
	foundFK := false
	for _, f := range res.Files {
		if f.Path == "flux-kustomization.yaml" {
			foundFK = true
		}
	}
	if !foundFK {
		t.Fatalf("expected flux-kustomization.yaml in rendered files")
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
