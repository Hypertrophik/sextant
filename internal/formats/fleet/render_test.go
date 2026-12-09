package fleet_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sextant/internal/formats/fleet"
	"sextant/internal/ir"
	"sextant/internal/validate"
)

var updateGolden = flag.Bool("update", false, "update golden test files")

func TestRenderFleetBundle(t *testing.T) {
	adapter := fleet.NewBundleAdapter()

	tests := []struct {
		name string
		spec *ir.DeploymentSpec
		opts ir.RenderOptions
	}{
		{
			name: "bundle-http-with-gitrepo",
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
				Targets: []ir.TargetOverride{
					{
						Name:            "prod",
						ClusterSelector: map[string]string{"env": "prod"},
						Values:          map[string]any{"controller": map[string]any{"replicaCount": 5}},
					},
				},
				Sync: ir.ProductionSyncPolicy(),
			},
			opts: ir.RenderOptions{
				FleetIncludeGitRepo:     true,
				FleetGitRepoURL:         "https://github.com/org/fleet-bundles",
				FleetGitBranch:          "main",
				FleetBundlePath:         "apps/ingress-nginx",
				FleetSeparateValuesFile: true,
			},
		},
		{
			name: "bundle-oci-with-valuesfrom",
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
				ValuesFrom: []ir.ValuesFromRef{
					{Kind: "ConfigMap", Name: "podinfo-cfg", ValuesKey: "values.yaml", Namespace: "podinfo"},
				},
				DependsOn: []ir.Dependency{
					{Name: "ingress-nginx"},
				},
				IgnoreDifferences: []ir.IgnoreRule{
					{Group: "apps", Version: "v1", Kind: "Deployment", JSONPointers: []string{"/spec/replicas"}},
				},
				Sync: ir.MinimalSyncPolicy(),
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
			for _, f := range res.Files {
				if f.Path == "gitrepo.yaml" && strings.Contains(f.Content, "targetNamespace:") {
					t.Fatalf("gitrepo.yaml must not emit targetNamespace alongside fleet.yaml defaultNamespace:\n%s", f.Content)
				}
			}
			assertGolden(t, filepath.Join("..", "..", "..", "testdata", "golden", "fleet", tc.name), res.Files)
		})
	}
}

func TestRenderFleetHelmOp(t *testing.T) {
	adapter := fleet.NewHelmOpAdapter()

	spec := &ir.DeploymentSpec{
		Name:            "podinfo",
		TargetNamespace: "podinfo",
		Source: ir.ChartSource{
			Kind:           ir.SourceOCI,
			Registry:       "ghcr.io",
			RepositoryPath: "stefanprodan/charts",
			Chart:          "podinfo",
			Version:        "6.17.0",
			AuthSecretRef:  "oci-secret",
		},
		Values: map[string]any{
			"replicaCount": 2,
		},
		Targets: []ir.TargetOverride{
			{
				Name:            "production",
				ClusterSelector: map[string]string{"env": "production"},
			},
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
	assertGolden(t, filepath.Join("..", "..", "..", "testdata", "golden", "fleet-helmop", "oci-podinfo"), res.Files)

	gitSpec := &ir.DeploymentSpec{
		Name: "git-app",
		Source: ir.ChartSource{
			Kind:    ir.SourceGit,
			RepoURL: "https://github.com/org/repo",
			GitPath: "charts/app",
		},
		Sync: ir.MinimalSyncPolicy(),
	}
	if _, err := adapter.Render(gitSpec, ir.RenderOptions{}); err == nil {
		t.Fatalf("expected HelmOp to reject Git source")
	}

	// Verify MatchAll / ParseFleetTarget emits valid clusterSelector: {} for HelmOp.
	targets, err := ir.ParseFleetTarget("all")
	if err != nil {
		t.Fatalf("ParseFleetTarget error: %v", err)
	}
	spec.Targets = targets
	resAll, err := adapter.Render(spec, ir.RenderOptions{})
	if err != nil {
		t.Fatalf("Render() MatchAll error: %v", err)
	}
	if valErrs := validate.Default().ValidateResult(resAll); len(valErrs) > 0 {
		t.Fatalf("schema validation failed for MatchAll HelmOp: %v", valErrs)
	}
}

func TestRenderFleetBundleRelativizesPathsAgainstBundlePath(t *testing.T) {
	adapter := fleet.NewBundleAdapter()

	cases := []struct {
		name           string
		spec           *ir.DeploymentSpec
		bundlePath     string
		wantFleetMatch string
		wantGitPath    string
	}{
		{
			name: "kustomize-same-dir",
			spec: &ir.DeploymentSpec{
				Name:            "kust-app",
				WorkloadKind:    ir.WorkloadKustomize,
				TargetNamespace: "apps",
				Source: ir.ChartSource{
					Kind:    ir.SourceGit,
					RepoURL: "https://github.com/org/apps",
					GitRef:  "main",
					GitPath: "kustomize-app",
				},
				Sync: ir.MinimalSyncPolicy(),
			},
			bundlePath:     "kustomize-app",
			wantFleetMatch: "kustomize:\n  dir: .",
			wantGitPath:    "kustomize-app",
		},
		{
			name: "kustomize-nested-subdir",
			spec: &ir.DeploymentSpec{
				Name:            "web-prod",
				WorkloadKind:    ir.WorkloadKustomize,
				TargetNamespace: "web",
				Source: ir.ChartSource{
					Kind:    ir.SourceGit,
					RepoURL: "https://github.com/org/apps",
					GitRef:  "main",
					GitPath: "apps/web/overlays/prod",
				},
				Sync: ir.MinimalSyncPolicy(),
			},
			bundlePath:     "apps/web",
			wantFleetMatch: "kustomize:\n  dir: overlays/prod",
			wantGitPath:    "apps/web/overlays/prod",
		},
		{
			name: "git-helm-same-dir",
			spec: &ir.DeploymentSpec{
				Name:            "git-helm",
				WorkloadKind:    ir.WorkloadHelm,
				TargetNamespace: "apps",
				Source: ir.ChartSource{
					Kind:    ir.SourceGit,
					RepoURL: "https://github.com/org/charts",
					GitRef:  "main",
					GitPath: "helm-chart-app",
				},
				Sync: ir.MinimalSyncPolicy(),
			},
			bundlePath:     "helm-chart-app",
			wantFleetMatch: "chart: .",
			wantGitPath:    "helm-chart-app",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := adapter.Render(tc.spec, ir.RenderOptions{
				FleetIncludeGitRepo: true,
				FleetBundlePath:     tc.bundlePath,
			})
			if err != nil {
				t.Fatalf("Render error: %v", err)
			}
			if valErrs := validate.Default().ValidateResult(res); len(valErrs) > 0 {
				t.Fatalf("schema validation failed: %v", valErrs)
			}

			var inputs []ir.InputFile
			var fleetYAML string
			for _, f := range res.Files {
				inputs = append(inputs, ir.InputFile{Path: f.Path, Content: []byte(f.Content)})
				if f.Path == "fleet.yaml" {
					fleetYAML = f.Content
				}
			}
			if !strings.Contains(fleetYAML, tc.wantFleetMatch) {
				t.Fatalf("expected fleet.yaml to contain %q, got:\n%s", tc.wantFleetMatch, fleetYAML)
			}

			parsed, err := adapter.Parse(inputs)
			if err != nil {
				t.Fatalf("Parse error: %v", err)
			}
			if got := parsed.Specs[0].Source.GitPath; got != tc.wantGitPath {
				t.Fatalf("round-trip Source.GitPath = %q, want %q", got, tc.wantGitPath)
			}
		})
	}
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

func TestRenderFleetDependsOnSelectorsAndDoNotDeploy(t *testing.T) {
	spec := &ir.DeploymentSpec{
		Name:            "podinfo",
		TargetNamespace: "podinfo",
		Labels:          map[string]string{"sextant.io/tier": "apps"},
		Source: ir.ChartSource{
			Kind: ir.SourceOCI, Registry: "ghcr.io", RepositoryPath: "stefanprodan/charts", Chart: "podinfo", Version: "6.17.0",
		},
		DependsOn: []ir.Dependency{{Name: "named-dep"}},
		Targets: []ir.TargetOverride{
			{Name: "dev", ClusterSelector: map[string]string{"env": "dev"}},
			{Name: "not-dev", MatchAll: true, DoNotDeploy: true},
		},
	}
	opts := ir.RenderOptions{FleetDependsOnSelectors: []map[string]string{{"sextant.io/tier": "infrastructure"}, {}}}
	val := validate.Default()

	res, err := fleet.NewBundleAdapter().Render(spec, opts)
	if err != nil {
		t.Fatal(err)
	}
	if errs := val.ValidateResult(res); len(errs) > 0 {
		t.Fatalf("fleet.yaml failed schema validation: %+v", errs)
	}
	fy := findFile(t, res.Files, "fleet.yaml")
	for _, want := range []string{
		"labels:\n  sextant.io/tier: apps",
		"dependsOn:\n  - name: named-dep\n  - selector:\n      matchLabels:\n        sextant.io/tier: infrastructure\n",
		"  - name: not-dev\n    clusterSelector: {}\n    doNotDeploy: true",
	} {
		if !strings.Contains(fy, want) {
			t.Fatalf("fleet.yaml missing %q:\n%s", want, fy)
		}
	}
	if strings.Count(fy, "selector:") != 1 {
		t.Fatalf("empty selector maps must be skipped:\n%s", fy)
	}

	spec.Targets = spec.Targets[:1]
	res, err = fleet.NewHelmOpAdapter().Render(spec, opts)
	if err != nil {
		t.Fatal(err)
	}
	if errs := val.ValidateResult(res); len(errs) > 0 {
		t.Fatalf("HelmOp failed schema validation: %+v", errs)
	}
	hop := findFile(t, res.Files, "helmop.yaml")
	if !strings.Contains(hop, "  labels:\n    sextant.io/tier: apps") || !strings.Contains(hop, "        sextant.io/tier: infrastructure") {
		t.Fatalf("HelmOp missing spec.labels or dependsOn selector:\n%s", hop)
	}
}

func findFile(t *testing.T, files []ir.GeneratedFile, name string) string {
	t.Helper()
	for _, f := range files {
		if f.Path == name {
			return f.Content
		}
	}
	t.Fatalf("missing generated file %s", name)
	return ""
}
