package formats_test

import (
	"reflect"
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
