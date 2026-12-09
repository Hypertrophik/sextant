package ir_test

import (
	"reflect"
	"testing"

	"sextant/internal/ir"
)

func TestParseOCIReference(t *testing.T) {
	tests := []struct {
		name         string
		raw          string
		wantRegistry string
		wantPath     string
		wantChart    string
		wantErr      bool
	}{
		{
			name:         "standard nested path",
			raw:          "oci://ghcr.io/stefanprodan/charts/podinfo",
			wantRegistry: "ghcr.io",
			wantPath:     "stefanprodan/charts",
			wantChart:    "podinfo",
		},
		{
			name:         "two segments with trailing slash",
			raw:          "oci://registry.example.com/mychart/",
			wantRegistry: "registry.example.com",
			wantPath:     "",
			wantChart:    "mychart",
		},
		{
			name:         "registry with port",
			raw:          "oci://localhost:5000/team/app",
			wantRegistry: "localhost:5000",
			wantPath:     "team",
			wantChart:    "app",
		},
		{
			name:    "missing scheme",
			raw:     "ghcr.io/stefanprodan/charts/podinfo",
			wantErr: true,
		},
		{
			name:    "only registry",
			raw:     "oci://ghcr.io",
			wantErr: true,
		},
		{
			name:    "embedded tag rejected",
			raw:     "oci://ghcr.io/stefanprodan/charts/podinfo:6.17.0",
			wantErr: true,
		},
		{
			name:    "empty segment rejected",
			raw:     "oci://ghcr.io//podinfo",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reg, path, chart, err := ir.ParseOCIReference(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if reg != tc.wantRegistry || path != tc.wantPath || chart != tc.wantChart {
				t.Fatalf("got (%q, %q, %q), want (%q, %q, %q)", reg, path, chart, tc.wantRegistry, tc.wantPath, tc.wantChart)
			}
		})
	}
}

func TestChartSourceOCIHelpers(t *testing.T) {
	s := ir.ChartSource{
		Kind:           ir.SourceOCI,
		Registry:       "ghcr.io",
		RepositoryPath: "stefanprodan/charts",
		Chart:          "podinfo",
	}
	if got := s.FullOCIURL(); got != "oci://ghcr.io/stefanprodan/charts/podinfo" {
		t.Fatalf("FullOCIURL() = %q", got)
	}
	if got := s.OCIRepoBase(); got != "ghcr.io/stefanprodan/charts" {
		t.Fatalf("OCIRepoBase() = %q", got)
	}
	if got := s.FluxHelmOCIRepoURL(); got != "oci://ghcr.io/stefanprodan/charts" {
		t.Fatalf("FluxHelmOCIRepoURL() = %q", got)
	}
}

func TestToDNS1123(t *testing.T) {
	cases := map[string]string{
		"Ingress_NGINX":     "ingress-nginx",
		"  My.App/v2  ":     "my-app-v2",
		"---":               "app",
		"a_very_long_name_" + "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx": "a-very-long-name-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
	}
	for in, want := range cases {
		if got := ir.ToDNS1123(in); got != want {
			t.Errorf("ToDNS1123(%q) = %q, want %q", in, got, want)
		}
		if len(ir.ToDNS1123(in)) > 63 {
			t.Errorf("ToDNS1123(%q) exceeded 63 chars", in)
		}
	}
}

func TestDeepMergeAndSetNestedValue(t *testing.T) {
	base := map[string]any{
		"replicaCount": 1,
		"service": map[string]any{
			"type": "ClusterIP",
			"port": 80,
		},
	}
	override := map[string]any{
		"service": map[string]any{
			"port": 8080,
		},
	}
	merged := ir.DeepMergeMaps(base, override)
	ir.SetNestedValue(merged, "ingress.enabled", "true")
	ir.SetNestedValue(merged, "ingress.weight", "1.5")

	want := map[string]any{
		"replicaCount": 1,
		"service": map[string]any{
			"type": "ClusterIP",
			"port": 8080,
		},
		"ingress": map[string]any{
			"enabled": true,
			"weight":  1.5,
		},
	}
	if !reflect.DeepEqual(merged, want) {
		t.Fatalf("merged = %#v, want %#v", merged, want)
	}
	// Ensure base map was not mutated.
	if base["service"].(map[string]any)["port"] != 80 {
		t.Fatalf("base map was mutated: %#v", base)
	}
}

func TestEffectiveValuesAndValidate(t *testing.T) {
	spec := &ir.DeploymentSpec{
		Name: "podinfo",
		Source: ir.ChartSource{
			Kind:           ir.SourceOCI,
			Registry:       "ghcr.io",
			RepositoryPath: "stefanprodan/charts",
			Chart:          "podinfo",
			Version:        "6.17.0",
		},
		ValuesYAML: "replicaCount: 2\nui:\n  color: blue\n",
		Values: map[string]any{
			"ui": map[string]any{
				"message": "hello",
			},
		},
	}
	if err := spec.Validate(); err != nil {
		t.Fatalf("Validate() unexpected error: %v", err)
	}
	vals, err := spec.EffectiveValues()
	if err != nil {
		t.Fatalf("EffectiveValues() unexpected error: %v", err)
	}
	ui := vals["ui"].(map[string]any)
	if ui["color"] != "blue" || ui["message"] != "hello" {
		t.Fatalf("unexpected merged ui map: %#v", ui)
	}

	var diags ir.Diagnostics
	diags.Add(ir.SeverityInfo, "INFO_1", "f", "msg", "")
	if diags.HasWarnings() || diags.HasErrors() {
		t.Fatalf("unexpected warnings/errors on info diagnostic")
	}
	diags.Add(ir.SeverityLossy, "LOSSY_1", "f", "msg", "fix")
	if !diags.HasWarnings() {
		t.Fatalf("expected HasWarnings() true for lossy diagnostic")
	}
	if len(diags.BySeverity(ir.SeverityLossy)) != 1 {
		t.Fatalf("expected 1 lossy diagnostic")
	}
}

func TestWorkloadKindValidationAndArgoImages(t *testing.T) {
	if got := (&ir.DeploymentSpec{}).EffectiveWorkloadKind(); got != ir.WorkloadHelm {
		t.Fatalf("expected empty WorkloadKind to default to helm, got %q", got)
	}
	var nilSpec *ir.DeploymentSpec
	if got := nilSpec.EffectiveWorkloadKind(); got != ir.WorkloadHelm {
		t.Fatalf("expected nil spec EffectiveWorkloadKind to return helm, got %q", got)
	}

	kindCases := map[string]ir.WorkloadKind{
		"":          ir.WorkloadHelm,
		"helm":      ir.WorkloadHelm,
		"kustomize": ir.WorkloadKustomize,
		"kust":      ir.WorkloadKustomize,
		"yaml":      ir.WorkloadRawYAML,
		"raw-yaml":  ir.WorkloadRawYAML,
		"directory": ir.WorkloadRawYAML,
	}
	for in, want := range kindCases {
		got, err := ir.ParseWorkloadKind(in)
		if err != nil || got != want {
			t.Fatalf("ParseWorkloadKind(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	if _, err := ir.ParseWorkloadKind("unknown"); err == nil {
		t.Fatalf("expected ParseWorkloadKind error on unknown kind")
	}

	nonHelmInvalid := &ir.DeploymentSpec{
		Name:         "app",
		WorkloadKind: ir.WorkloadKustomize,
		Source: ir.ChartSource{
			Kind:    ir.SourceHelmRepo,
			RepoURL: "https://example.com/charts",
			Chart:   "app",
		},
	}
	if err := nonHelmInvalid.Validate(); err == nil {
		t.Fatalf("expected non-Helm workload to reject SourceHelmRepo")
	}

	nonHelmValid := &ir.DeploymentSpec{
		Name:         "app",
		WorkloadKind: ir.WorkloadKustomize,
		Source: ir.ChartSource{
			Kind:    ir.SourceGit,
			RepoURL: "https://github.com/org/apps",
			GitPath: "overlays/prod",
		},
	}
	if err := nonHelmValid.Validate(); err != nil {
		t.Fatalf("unexpected Validate error for Git kustomize spec: %v", err)
	}

	imgCases := []struct {
		raw  string
		want ir.KustomizeImage
	}{
		{
			raw:  "localhost:5000/org/app:v2",
			want: ir.KustomizeImage{Name: "localhost:5000/org/app", NewTag: "v2"},
		},
		{
			raw:  "old=new:v1",
			want: ir.KustomizeImage{Name: "old", NewName: "new", NewTag: "v1"},
		},
		{
			raw:  "ghcr.io/org/app@sha256:abc",
			want: ir.KustomizeImage{Name: "ghcr.io/org/app", Digest: "sha256:abc"},
		},
		{
			raw:  "localhost:5000/org/app",
			want: ir.KustomizeImage{Name: "localhost:5000/org/app"},
		},
	}
	for _, tc := range imgCases {
		parsed := ir.ParseArgoImage(tc.raw)
		if !reflect.DeepEqual(parsed, tc.want) {
			t.Fatalf("ParseArgoImage(%q) = %+v, want %+v", tc.raw, parsed, tc.want)
		}
		if formatted := ir.FormatArgoImage(parsed); formatted != tc.raw {
			t.Fatalf("FormatArgoImage(%+v) = %q, want %q", parsed, formatted, tc.raw)
		}
	}
}
