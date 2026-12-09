package arch_test

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"sextant/internal/arch"
	"sextant/internal/export"
	"sextant/internal/formats"
	"sextant/internal/ir"
	"sextant/internal/validate"

	"go.yaml.in/yaml/v3"
)

func TestScaffoldAllFormatsAndTopologiesValidateCleanly(t *testing.T) {
	allFormats := []ir.Format{
		ir.FormatFlux,
		ir.FormatArgo,
		ir.FormatFleetBundle,
		ir.FormatFleetHelmOp,
	}
	allTopologies := []arch.TopologyKind{
		arch.TopologySingleTiered,
		arch.TopologyEnvironments,
		arch.TopologyFleetMatrix,
	}

	val := validate.Default()
	reg := formats.NewDefaultRegistry()

	for _, f := range allFormats {
		for _, topo := range allTopologies {
			t.Run(string(f)+"/"+string(topo), func(t *testing.T) {
				bp := &arch.Blueprint{
					Name:       "demo-platform",
					Format:     f,
					Topology:   topo,
					GitRepoURL: "https://github.com/acme/gitops-platform.git",
					GitBranch:  "main",
				}
				res, err := arch.Scaffold(bp)
				if err != nil {
					t.Fatalf("Scaffold(%s, %s) failed: %v", f, topo, err)
				}
				if len(res.Files) == 0 {
					t.Fatalf("expected generated files from Scaffold")
				}
				if valErrs := val.ValidateResult(res); len(valErrs) > 0 {
					t.Fatalf("CRD schema validation failed for (%s, %s): %+v", f, topo, valErrs)
				}

				tmp := t.TempDir()
				if _, err := export.WriteFiles(tmp, res.Files, false); err != nil {
					t.Fatalf("WriteFiles failed: %v", err)
				}

				// Verify FindBlueprintUpwards finds .sextant.yaml from nested subdirs.
				nested := filepath.Join(tmp, "apps", "overlays", "prod", "podinfo")
				foundRoot, loadedBP, ok := arch.FindBlueprintUpwards(nested)
				if !ok || foundRoot != tmp || loadedBP.Format != f || loadedBP.Topology != topo {
					t.Fatalf("FindBlueprintUpwards(%s) = (%q, %+v, %v), want %q", nested, foundRoot, loadedBP, ok, tmp)
				}

				// Verify InspectRepo reports zero layout errors/warnings on freshly scaffolded repo.
				summary, err := arch.InspectRepo(tmp, reg)
				if err != nil {
					t.Fatalf("InspectRepo failed: %v", err)
				}
				if summary.HasWarnings() || summary.HasErrors() {
					t.Fatalf("expected freshly scaffolded repo (%s, %s) to have 0 warnings/errors, got:\n%s",
						f, topo, arch.FormatTree(summary))
				}
			})
		}
	}
}

func TestPlanAndExecutePlacementAcrossEngines(t *testing.T) {
	reg := formats.NewDefaultRegistry()
	val := validate.Default()

	sampleSpec := func() *ir.DeploymentSpec {
		return &ir.DeploymentSpec{
			Name:            "podinfo",
			TargetNamespace: "podinfo",
			Source: ir.ChartSource{
				Kind:           ir.SourceOCI,
				Registry:       "ghcr.io",
				RepositoryPath: "stefanprodan/charts",
				Chart:          "podinfo",
				Version:        "6.17.0",
			},
			Values: map[string]any{"replicaCount": 2},
			Sync:   ir.ProductionSyncPolicy(),
		}
	}

	t.Run("flux-environments-base-and-overlay", func(t *testing.T) {
		repoDir := t.TempDir()
		bp := &arch.Blueprint{
			Format:   ir.FormatFlux,
			Topology: arch.TopologyEnvironments,
		}
		scaffRes, err := arch.Scaffold(bp)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := export.WriteFiles(repoDir, scaffRes.Files, false); err != nil {
			t.Fatal(err)
		}

		// Base placement (all environments)
		planBase, _, err := arch.PlanPlacement(bp, reg, sampleSpec(), arch.PlacementOptions{
			Tier:        "apps",
			Environment: "all",
		})
		if err != nil {
			t.Fatal(err)
		}
		if planBase.AppRelDir != filepath.Join("apps", "base", "podinfo") {
			t.Fatalf("unexpected base AppRelDir: %s", planBase.AppRelDir)
		}
		if _, updated, err := arch.ExecutePlacement(repoDir, planBase, false); err != nil {
			t.Fatal(err)
		} else if len(updated) != 1 {
			t.Fatalf("expected parent base kustomization update, got %v", updated)
		}

		// Prod overlay placement
		planProd, _, err := arch.PlanPlacement(bp, reg, sampleSpec(), arch.PlacementOptions{
			Tier:        "apps",
			Environment: "prod",
		})
		if err != nil {
			t.Fatal(err)
		}
		if planProd.AppRelDir != filepath.Join("apps", "overlays", "prod", "podinfo") {
			t.Fatalf("unexpected overlay AppRelDir: %s", planProd.AppRelDir)
		}
		if _, _, err := arch.ExecutePlacement(repoDir, planProd, false); err != nil {
			t.Fatal(err)
		}

		baseKust, err := os.ReadFile(filepath.Join(repoDir, "apps", "base", "kustomization.yaml"))
		if err != nil || !strings.Contains(string(baseKust), "podinfo") {
			t.Fatalf("expected apps/base/kustomization.yaml to register podinfo, got err=%v:\n%s", err, string(baseKust))
		}
		prodKust, err := os.ReadFile(filepath.Join(repoDir, "apps", "overlays", "prod", "kustomization.yaml"))
		if err != nil || !strings.Contains(string(prodKust), "podinfo") {
			t.Fatalf("expected apps/overlays/prod/kustomization.yaml to register podinfo, got err=%v:\n%s", err, string(prodKust))
		}

		reports, err := val.ValidatePath(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, rep := range reports {
			if len(rep.Errors) > 0 {
				t.Fatalf("schema error in %s: %+v", rep.Path, rep.Errors)
			}
		}

		summary, err := arch.InspectRepo(repoDir, reg)
		if err != nil {
			t.Fatal(err)
		}
		if summary.HasWarnings() || summary.HasErrors() {
			t.Fatalf("expected clean lint after placement, got:\n%s", arch.FormatTree(summary))
		}
	})

	t.Run("argocd-sync-wave-and-parent-kust", func(t *testing.T) {
		repoDir := t.TempDir()
		bp := &arch.Blueprint{
			Format:   ir.FormatArgo,
			Topology: arch.TopologySingleTiered,
		}
		scaffRes, err := arch.Scaffold(bp)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := export.WriteFiles(repoDir, scaffRes.Files, false); err != nil {
			t.Fatal(err)
		}

		plan, _, err := arch.PlanPlacement(bp, reg, sampleSpec(), arch.PlacementOptions{
			Tier: "infrastructure",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := arch.ExecutePlacement(repoDir, plan, false); err != nil {
			t.Fatal(err)
		}
		appRaw, err := os.ReadFile(filepath.Join(repoDir, "infrastructure", "podinfo", "application.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(appRaw), `argocd.argoproj.io/sync-wave: "1"`) {
			t.Fatalf("expected tier 1 sync-wave annotation in application.yaml:\n%s", string(appRaw))
		}
	})

	t.Run("fleet-bundle-target-customizations", func(t *testing.T) {
		repoDir := t.TempDir()
		bp := &arch.Blueprint{
			Format:   ir.FormatFleetBundle,
			Topology: arch.TopologyFleetMatrix,
		}
		scaffRes, err := arch.Scaffold(bp)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := export.WriteFiles(repoDir, scaffRes.Files, false); err != nil {
			t.Fatal(err)
		}

		plan, _, err := arch.PlanPlacement(bp, reg, sampleSpec(), arch.PlacementOptions{
			Tier:        "apps",
			Environment: "all",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := arch.ExecutePlacement(repoDir, plan, false); err != nil {
			t.Fatal(err)
		}
		fleetRaw, err := os.ReadFile(filepath.Join(repoDir, "apps", "podinfo", "fleet.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(fleetRaw), "targetCustomizations:") || !strings.Contains(string(fleetRaw), "env: prod") {
			t.Fatalf("expected targetCustomizations for blueprint environments in fleet.yaml:\n%s", string(fleetRaw))
		}
	})

	t.Run("fleet-helmop-registration", func(t *testing.T) {
		repoDir := t.TempDir()
		bp := &arch.Blueprint{
			Format:   ir.FormatFleetHelmOp,
			Topology: arch.TopologyEnvironments,
		}
		scaffRes, err := arch.Scaffold(bp)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := export.WriteFiles(repoDir, scaffRes.Files, false); err != nil {
			t.Fatal(err)
		}

		plan, _, err := arch.PlanPlacement(bp, reg, sampleSpec(), arch.PlacementOptions{
			Tier:        "apps",
			Environment: "staging",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := arch.ExecutePlacement(repoDir, plan, false); err != nil {
			t.Fatal(err)
		}
		hopRaw, err := os.ReadFile(filepath.Join(repoDir, "apps", "podinfo", "helmop.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(hopRaw), "env: staging") {
			t.Fatalf("expected staging clusterSelector in helmop.yaml:\n%s", string(hopRaw))
		}
	})
}

func TestInspectRepoDetectsAllAntiPatterns(t *testing.T) {
	tmp := t.TempDir()

	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. FLAT_MONOREPO_SPRAWL: two HelmReleases in deploy/
	write("deploy/one.yaml", "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata:\n  name: app-one\nspec:\n  interval: 10m\n")
	write("deploy/two.yaml", "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata:\n  name: app-two\nspec:\n  interval: 10m\n")

	// 2. FLUX_KUSTOMIZATION_SELF_REFERENCED
	write("selfdir/kustomization.yaml", "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - flux-kust.yaml\n")
	write("selfdir/flux-kust.yaml", "apiVersion: kustomize.toolkit.fluxcd.io/v1\nkind: Kustomization\nmetadata:\n  name: self\nspec:\n  interval: 10m\n  path: ./selfdir\n  prune: true\n  sourceRef:\n    kind: GitRepository\n    name: flux-system\n")

	// 3. ORPHAN_WORKLOAD_DIR: apps/kustomization.yaml omits apps/orphan/
	write("apps/kustomization.yaml", "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: []\n")
	write("apps/orphan/helmrelease.yaml", "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata:\n  name: orphan\nspec:\n  interval: 10m\n")

	// 4. MISSING_TIER_DEPENDENCY_ORDER: clusters/prod/ has two Flux Kustomizations with no dependsOn
	write("clusters/prod/infra.yaml", "apiVersion: kustomize.toolkit.fluxcd.io/v1\nkind: Kustomization\nmetadata:\n  name: infra\nspec:\n  interval: 10m\n  path: ./infra\n  prune: true\n  sourceRef:\n    kind: GitRepository\n    name: flux-system\n")
	write("clusters/prod/apps.yaml", "apiVersion: kustomize.toolkit.fluxcd.io/v1\nkind: Kustomization\nmetadata:\n  name: apps\nspec:\n  interval: 10m\n  path: ./apps\n  prune: true\n  sourceRef:\n    kind: GitRepository\n    name: flux-system\n")

	// 5. FLEET_GITREPO_NAMESPACE_LOCK
	write("fleet-apps/redis/fleet.yaml", "name: redis\ndefaultNamespace: redis\n")
	write("fleet-gitrepo.yaml", "apiVersion: fleet.cattle.io/v1alpha1\nkind: GitRepo\nmetadata:\n  name: fleet-apps\nspec:\n  repo: https://github.com/org/repo\n  targetNamespace: redis\n")

	// 6. DUPLICATE_ENVIRONMENT_MANIFEST: same HelmRelease across dev/ and prod/ with no base/
	write("envs/dev/web/hr.yaml", "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata:\n  name: web\nspec:\n  interval: 10m\n")
	write("envs/prod/web/hr.yaml", "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata:\n  name: web\nspec:\n  interval: 10m\n")

	summary, err := arch.InspectRepo(tmp, formats.NewDefaultRegistry())
	if err != nil {
		t.Fatalf("InspectRepo failed: %v", err)
	}

	codes := map[string]bool{}
	for _, f := range summary.Findings {
		codes[f.Code] = true
	}

	expected := []string{
		"FLAT_MONOREPO_SPRAWL",
		"FLUX_KUSTOMIZATION_SELF_REFERENCED",
		"ORPHAN_WORKLOAD_DIR",
		"MISSING_TIER_DEPENDENCY_ORDER",
		"FLEET_GITREPO_NAMESPACE_LOCK",
		"DUPLICATE_ENVIRONMENT_MANIFEST",
	}
	for _, code := range expected {
		if !codes[code] {
			t.Errorf("expected lint code %s to be detected; got findings:\n%s", code, arch.FormatTree(summary))
		}
	}
}

func TestBlueprintCSVAndValidationErrors(t *testing.T) {
	if _, err := arch.ParseTiersCSV("crds, , apps"); err == nil {
		t.Fatalf("expected error on empty tier element")
	}
	if _, err := arch.ParseTiersCSV("apps, apps"); err == nil {
		t.Fatalf("expected error on duplicate tier")
	}
	if _, err := arch.ParseEnvironmentsCSV("dev, dev"); err == nil {
		t.Fatalf("expected error on duplicate env")
	}

	cycleBP := &arch.Blueprint{
		Format:   ir.FormatFlux,
		Topology: arch.TopologySingleTiered,
		Tiers: []arch.TierSpec{
			{Name: "a", Order: 0, DependsOn: []string{"b"}},
			{Name: "b", Order: 1, DependsOn: []string{"a"}},
		},
		Environments: []arch.EnvironmentSpec{{Name: "main"}},
	}
	if err := cycleBP.Validate(); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected dependency cycle error, got %v", err)
	}
}

func TestLoadBlueprintRejectsSymlink(t *testing.T) {
	tmp := t.TempDir()
	outside := filepath.Join(tmp, "outside.yaml")
	if err := os.WriteFile(outside, []byte("version: v1\nformat: flux\ntopology: single-tiered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bpLink := filepath.Join(repoDir, arch.BlueprintFileName)
	if err := os.Symlink(outside, bpLink); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if _, err := arch.LoadBlueprint(repoDir); err == nil {
		t.Fatalf("expected LoadBlueprint to reject symlinked .sextant.yaml")
	}
	if _, _, found := arch.FindBlueprintUpwards(repoDir); found {
		t.Fatalf("expected FindBlueprintUpwards to ignore symlinked .sextant.yaml")
	}
}

func TestLintAndTreeSanitizeTerminalEscapes(t *testing.T) {
	f := arch.LintFinding{
		Severity:   ir.SeverityWarning,
		Code:       "TEST",
		Path:       "apps/\x1b]52;c;SGVsbG8=\x07",
		Message:    "bad\x1b[2Jmsg",
		Suggestion: "fix\x1b[31m",
	}
	s := f.String()
	if strings.ContainsAny(s, "\x1b\x07") {
		t.Fatalf("LintFinding.String leaked terminal escapes: %q", s)
	}

	summary := &arch.RepoSummary{
		RootDir: "/tmp/repo\x1b]0;pwned\x07",
		Workloads: []arch.DiscoveredWorkload{{
			Kind:     "HelmRelease",
			Name:     "app\x1b[2J",
			FilePath: "apps/app\x1b[31m/hr.yaml",
		}},
		Findings: []arch.LintFinding{f},
	}
	tree := arch.FormatTree(summary)
	if strings.ContainsAny(tree, "\x1b\x07") {
		t.Fatalf("FormatTree leaked terminal escapes: %q", tree)
	}
}

func TestExecutePlacementPreFlightRejectsSymlinkedKustomizationWithoutPartialWrites(t *testing.T) {
	repoDir := t.TempDir()
	bp := &arch.Blueprint{
		Format:   ir.FormatFlux,
		Topology: arch.TopologyEnvironments,
	}
	scaffRes, err := arch.Scaffold(bp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := export.WriteFiles(repoDir, scaffRes.Files, false); err != nil {
		t.Fatal(err)
	}

	outside := filepath.Join(t.TempDir(), "outside-kust.yaml")
	if err := os.WriteFile(outside, []byte("KEEP\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	kustPath := filepath.Join(repoDir, "apps", "base", "kustomization.yaml")
	if err := os.Remove(kustPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, kustPath); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	plan, _, err := arch.PlanPlacement(bp, formats.NewDefaultRegistry(), &ir.DeploymentSpec{
		Name:            "sym-app",
		TargetNamespace: "sym-app",
		Source: ir.ChartSource{
			Kind:           ir.SourceOCI,
			Registry:       "ghcr.io",
			RepositoryPath: "stefanprodan/charts",
			Chart:          "podinfo",
			Version:        "6.17.0",
		},
		Sync: ir.ProductionSyncPolicy(),
	}, arch.PlacementOptions{Tier: "apps"})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := arch.ExecutePlacement(repoDir, plan, false); err == nil {
		t.Fatalf("expected ExecutePlacement to reject symlinked parent kustomization.yaml")
	}
	if _, err := os.Stat(filepath.Join(repoDir, "apps", "base", "sym-app")); !os.IsNotExist(err) {
		t.Fatalf("expected zero workload files written on pre-flight failure, stat err=%v", err)
	}
}

func TestInspectRepoSurfacesSymlinkBlueprintAndManifestWarnings(t *testing.T) {
	tmp := t.TempDir()
	outsideBP := filepath.Join(tmp, "outside-bp.yaml")
	if err := os.WriteFile(outsideBP, []byte("version: v1\nformat: flux\ntopology: single-tiered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideKust := filepath.Join(tmp, "outside-kust.yaml")
	if err := os.WriteFile(outsideKust, []byte("apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repoDir, "apps", "base"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideBP, filepath.Join(repoDir, arch.BlueprintFileName)); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if err := os.Symlink(outsideKust, filepath.Join(repoDir, "apps", "base", "kustomization.yaml")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	summary, err := arch.InspectRepo(repoDir, formats.NewDefaultRegistry())
	if err != nil {
		t.Fatalf("InspectRepo failed: %v", err)
	}
	codes := map[string]bool{}
	for _, f := range summary.Findings {
		codes[f.Code] = true
	}
	if !codes["BLUEPRINT_INVALID"] || !codes["SYMLINK_MANIFEST_IGNORED"] {
		t.Fatalf("expected BLUEPRINT_INVALID and SYMLINK_MANIFEST_IGNORED, got:\n%s", arch.FormatTree(summary))
	}
}

func TestFindBlueprintUpwardsStopsAtSymlinkedBlueprint(t *testing.T) {
	tmp := t.TempDir()
	parentRepo := filepath.Join(tmp, "parent")
	childRepo := filepath.Join(parentRepo, "child")
	if err := os.MkdirAll(childRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentRepo, arch.BlueprintFileName), []byte("version: v1\nformat: flux\ntopology: single-tiered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideBP := filepath.Join(tmp, "outside.yaml")
	if err := os.WriteFile(outsideBP, []byte("version: v1\nformat: argocd\ntopology: single-tiered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideBP, filepath.Join(childRepo, arch.BlueprintFileName)); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if root, _, found := arch.FindBlueprintUpwards(childRepo); found {
		t.Fatalf("expected FindBlueprintUpwards to stop at symlinked child .sextant.yaml rather than climbing to %q", root)
	}
}

func writeRepoFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func findingCodes(s *arch.RepoSummary) map[string]bool {
	codes := map[string]bool{}
	for _, f := range s.Findings {
		codes[f.Code] = true
	}
	return codes
}

const bootstrapGotkSync = "apiVersion: kustomize.toolkit.fluxcd.io/v1\nkind: Kustomization\nmetadata:\n  name: flux-system\n  namespace: flux-system\nspec:\n  interval: 10m\n  path: ./clusters/dev\n  prune: true\n  sourceRef:\n    kind: GitRepository\n    name: flux-system\n"

func TestFluxScaffoldLeavesClusterDirsToBootstrap(t *testing.T) {
	for _, topo := range []arch.TopologyKind{arch.TopologySingleTiered, arch.TopologyEnvironments, arch.TopologyFleetMatrix} {
		t.Run(string(topo), func(t *testing.T) {
			res, err := arch.Scaffold(&arch.Blueprint{Format: ir.FormatFlux, Topology: topo})
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range res.Files {
				if strings.HasPrefix(f.Path, "clusters/") && path.Base(f.Path) == "kustomization.yaml" {
					t.Fatalf("Flux scaffold must not write %s: it would hide clusters/<env>/flux-system from the bootstrap Kustomization", f.Path)
				}
			}

			// Simulate `flux bootstrap --path=clusters/<env>` and confirm the repo still lints clean.
			tmp := t.TempDir()
			if _, err := export.WriteFiles(tmp, res.Files, false); err != nil {
				t.Fatal(err)
			}
			env := "dev"
			if topo == arch.TopologySingleTiered {
				env = "main"
			}
			writeRepoFile(t, tmp, "clusters/"+env+"/flux-system/gotk-sync.yaml", strings.ReplaceAll(bootstrapGotkSync, "clusters/dev", "clusters/"+env))
			writeRepoFile(t, tmp, "clusters/"+env+"/flux-system/kustomization.yaml", "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - gotk-sync.yaml\n")
			summary, err := arch.InspectRepo(tmp, formats.NewDefaultRegistry())
			if err != nil {
				t.Fatal(err)
			}
			if summary.HasErrors() || summary.HasWarnings() {
				t.Fatalf("bootstrapped scaffold should lint clean, got:\n%s", arch.FormatTree(summary))
			}
		})
	}
}

func TestLintFluxBootstrapExcluded(t *testing.T) {
	cases := []struct {
		name      string
		resources string
		want      bool
	}{
		{"omits flux-system", "  - apps.yaml\n", true},
		{"lists flux-system", "  - flux-system\n  - apps.yaml\n", false},
		{"lists flux-system with ./ prefix", "  - ./flux-system\n  - apps.yaml\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			writeRepoFile(t, tmp, "clusters/dev/flux-system/gotk-sync.yaml", bootstrapGotkSync)
			writeRepoFile(t, tmp, "clusters/dev/apps.yaml", "apiVersion: kustomize.toolkit.fluxcd.io/v1\nkind: Kustomization\nmetadata:\n  name: apps\nspec:\n  interval: 10m\n  path: ./apps\n  prune: true\n  sourceRef:\n    kind: GitRepository\n    name: flux-system\n")
			writeRepoFile(t, tmp, "clusters/dev/kustomization.yaml", "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n"+tc.resources)
			summary, err := arch.InspectRepo(tmp, formats.NewDefaultRegistry())
			if err != nil {
				t.Fatal(err)
			}
			if got := findingCodes(summary)["FLUX_BOOTSTRAP_EXCLUDED"]; got != tc.want {
				t.Fatalf("FLUX_BOOTSTRAP_EXCLUDED = %v, want %v; findings:\n%s", got, tc.want, arch.FormatTree(summary))
			}
		})
	}

	// No flux-system dir (pre-bootstrap) → no finding even without the entry.
	tmp := t.TempDir()
	writeRepoFile(t, tmp, "clusters/dev/kustomization.yaml", "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - apps.yaml\n")
	summary, err := arch.InspectRepo(tmp, formats.NewDefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if findingCodes(summary)["FLUX_BOOTSTRAP_EXCLUDED"] {
		t.Fatalf("FLUX_BOOTSTRAP_EXCLUDED must not fire before bootstrap creates flux-system/")
	}
}

func TestExampleClusterRepoLintsClean(t *testing.T) {
	summary, err := arch.InspectRepo(filepath.Join("..", "..", "examples", "cluster-repo"), formats.NewDefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if summary.Blueprint == nil {
		t.Fatalf("expected examples/cluster-repo to carry a valid %s", arch.BlueprintFileName)
	}
	if summary.HasErrors() || summary.HasWarnings() {
		t.Fatalf("examples/cluster-repo should lint clean, got:\n%s", arch.FormatTree(summary))
	}
}

func TestLocateBlueprintDistinguishesMissingFromInvalid(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	nested := filepath.Join(repo, "apps", "base")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, _, err := arch.LocateBlueprint(nested); !errors.Is(err, arch.ErrBlueprintNotFound) {
		t.Fatalf("LocateBlueprint without blueprint = %v, want ErrBlueprintNotFound", err)
	}

	writeRepoFile(t, repo, arch.BlueprintFileName, "version: v1\nformat: flux\ntopology: no-such-topology\n")
	_, _, err := arch.LocateBlueprint(nested)
	if err == nil || errors.Is(err, arch.ErrBlueprintNotFound) || !strings.Contains(err.Error(), "no-such-topology") {
		t.Fatalf("LocateBlueprint with invalid blueprint = %v, want the validation error", err)
	}
	if _, _, ok := arch.FindBlueprintUpwards(nested); ok {
		t.Fatalf("FindBlueprintUpwards must report not-found for an invalid blueprint")
	}

	writeRepoFile(t, repo, arch.BlueprintFileName, "version: v1\nformat: flux\ntopology: single-tiered\n")
	root, bp, err := arch.LocateBlueprint(nested)
	if err != nil || root != repo || bp.Topology != arch.TopologySingleTiered {
		t.Fatalf("LocateBlueprint = (%q, %+v, %v), want %q", root, bp, err, repo)
	}
}

func TestApplyDefaultsSortsTiersWithoutMutatingCaller(t *testing.T) {
	tiers := []arch.TierSpec{
		{Name: "apps", Order: 2, DependsOn: []string{"infra"}},
		{Name: "crds", Order: 0},
		{Name: "infra", Order: 1, DependsOn: []string{"crds"}},
	}
	bp := &arch.Blueprint{Format: ir.FormatFlux, Topology: arch.TopologySingleTiered, Tiers: tiers}
	bp.ApplyDefaults()
	if got := []string{bp.Tiers[0].Name, bp.Tiers[1].Name, bp.Tiers[2].Name}; strings.Join(got, ",") != "crds,infra,apps" {
		t.Fatalf("tiers not sorted by order: %v", got)
	}
	if tiers[0].Name != "apps" {
		t.Fatalf("ApplyDefaults mutated the caller's tier slice: %+v", tiers)
	}
}

func TestApplyDefaultsDerivesOrderFromDependsOnWhenOmitted(t *testing.T) {
	raw := "version: v1\nformat: argocd\ntopology: single-tiered\ntiers:\n" +
		"  - name: apps\n    dependsOn: [platform, crds]\n" +
		"  - name: platform\n    dependsOn: [crds]\n" +
		"  - name: crds\n" +
		"  - name: observability\n    dependsOn: [crds]\n"
	tmp := t.TempDir()
	writeRepoFile(t, tmp, arch.BlueprintFileName, raw)
	bp, err := arch.LoadBlueprint(tmp)
	if err != nil {
		t.Fatalf("blueprint without explicit order should load: %v", err)
	}
	want := map[string]int{"crds": 0, "platform": 1, "observability": 1, "apps": 2}
	for _, tier := range bp.Tiers {
		if tier.Order != want[tier.Name] {
			t.Errorf("tier %s order = %d, want %d", tier.Name, tier.Order, want[tier.Name])
		}
	}
	if bp.Tiers[0].Name != "crds" || bp.Tiers[len(bp.Tiers)-1].Name != "apps" {
		t.Fatalf("expected crds first and apps last, got %+v", bp.Tiers)
	}
}

func TestValidateRejectsOrderThatContradictsDependsOn(t *testing.T) {
	bp := &arch.Blueprint{
		Format:   ir.FormatArgo,
		Topology: arch.TopologySingleTiered,
		Tiers: []arch.TierSpec{
			{Name: "crds", Order: 1},
			{Name: "apps", Order: 0, DependsOn: []string{"crds"}},
		},
	}
	bp.ApplyDefaults()
	err := bp.Validate()
	if err == nil || !strings.Contains(err.Error(), "lower order") {
		t.Fatalf("Validate = %v, want an order/dependsOn conflict", err)
	}

	cyc := &arch.Blueprint{
		Format:   ir.FormatFlux,
		Topology: arch.TopologySingleTiered,
		Tiers: []arch.TierSpec{
			{Name: "a", DependsOn: []string{"b"}},
			{Name: "b", DependsOn: []string{"a"}},
		},
	}
	cyc.ApplyDefaults()
	if err := cyc.Validate(); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("Validate on a cycle = %v, want the cycle reported (not an order conflict)", err)
	}
}

func TestPlanPlacementDefaultsToHighestOrderTier(t *testing.T) {
	bp := &arch.Blueprint{
		Format:   ir.FormatFlux,
		Topology: arch.TopologySingleTiered,
		Tiers: []arch.TierSpec{
			{Name: "apps", Order: 1, DependsOn: []string{"crds"}},
			{Name: "crds", Order: 0},
		},
	}
	plan, _, err := arch.PlanPlacement(bp, nil, podinfoSpec(), arch.PlacementOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Tier.Name != "apps" {
		t.Fatalf("default tier = %q, want apps (highest order) even when listed first", plan.Tier.Name)
	}
}

func TestArgoScaffoldTierAppsTargetDefaultNamespace(t *testing.T) {
	for _, topo := range []arch.TopologyKind{arch.TopologySingleTiered, arch.TopologyEnvironments} {
		res, err := arch.Scaffold(&arch.Blueprint{Format: ir.FormatArgo, Topology: topo})
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, f := range res.Files {
			if !strings.HasSuffix(f.Path, "-app.yaml") || strings.HasSuffix(f.Path, "root-app.yaml") {
				continue
			}
			checked++
			if !strings.Contains(f.Content, "destination:\n") || !strings.Contains(f.Content, "namespace: default") {
				t.Fatalf("%s/%s: tier Application must target namespace default, got:\n%s", topo, f.Path, f.Content)
			}
		}
		if checked == 0 {
			t.Fatalf("%s: no tier Applications found", topo)
		}
	}
}

func podinfoSpec() *ir.DeploymentSpec {
	return &ir.DeploymentSpec{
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
}

func fileByBase(t *testing.T, files []ir.GeneratedFile, base string) ir.GeneratedFile {
	t.Helper()
	for _, f := range files {
		if path.Base(f.Path) == base {
			return f
		}
	}
	t.Fatalf("no generated file named %s", base)
	return ir.GeneratedFile{}
}

func mustYAMLMap(t *testing.T, content string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal([]byte(content), &m); err != nil {
		t.Fatalf("parse YAML: %v\n%s", err, content)
	}
	return m
}

func dependsOnTierSelectors(t *testing.T, raw any) []string {
	t.Helper()
	list, _ := raw.([]any)
	var tiers []string
	for _, item := range list {
		sel, _ := item.(map[string]any)["selector"].(map[string]any)
		ml, _ := sel["matchLabels"].(map[string]any)
		if v, ok := ml[arch.TierLabel].(string); ok {
			tiers = append(tiers, v)
		}
	}
	return tiers
}

func TestFleetPlacementAddsTierLabelsAndDependsOn(t *testing.T) {
	val := validate.Default()
	for _, format := range []ir.Format{ir.FormatFleetBundle, ir.FormatFleetHelmOp} {
		bp := &arch.Blueprint{Format: format, Topology: arch.TopologyEnvironments}
		for tierName, wantDeps := range map[string][]string{"crds": nil, "infrastructure": {"crds"}, "apps": {"infrastructure"}} {
			t.Run(string(format)+"/"+tierName, func(t *testing.T) {
				plan, res, err := arch.PlanPlacement(bp, nil, podinfoSpec(), arch.PlacementOptions{Tier: tierName})
				if err != nil {
					t.Fatal(err)
				}
				if errs := val.ValidateResult(res); len(errs) > 0 {
					t.Fatalf("schema validation failed: %+v", errs)
				}
				var labels map[string]any
				var deps []string
				if format == ir.FormatFleetBundle {
					doc := mustYAMLMap(t, fileByBase(t, plan.Files, "fleet.yaml").Content)
					labels, _ = doc["labels"].(map[string]any)
					deps = dependsOnTierSelectors(t, doc["dependsOn"])
				} else {
					spec, _ := mustYAMLMap(t, fileByBase(t, plan.Files, "helmop.yaml").Content)["spec"].(map[string]any)
					labels, _ = spec["labels"].(map[string]any)
					deps = dependsOnTierSelectors(t, spec["dependsOn"])
				}
				if labels[arch.TierLabel] != tierName {
					t.Fatalf("bundle labels = %v, want %s=%s", labels, arch.TierLabel, tierName)
				}
				if strings.Join(deps, ",") != strings.Join(wantDeps, ",") {
					t.Fatalf("dependsOn tier selectors = %v, want %v", deps, wantDeps)
				}
			})
		}
	}
}

func TestFleetPlacementDoesNotMutateCallerSpec(t *testing.T) {
	spec := podinfoSpec()
	spec.Labels = map[string]string{"team": "web"}
	opts := arch.PlacementOptions{Tier: "apps", RenderOpts: ir.RenderOptions{FleetDependsOnSelectors: []map[string]string{{"extra": "dep"}}}}
	if _, _, err := arch.PlanPlacement(&arch.Blueprint{Format: ir.FormatFleetBundle}, nil, spec, opts); err != nil {
		t.Fatal(err)
	}
	if _, leaked := spec.Labels[arch.TierLabel]; leaked || len(opts.RenderOpts.FleetDependsOnSelectors) != 1 {
		t.Fatalf("PlanPlacement mutated caller state: labels=%v selectors=%v", spec.Labels, opts.RenderOpts.FleetDependsOnSelectors)
	}
}

func TestFleetEnvPlacementConfinesBundleToEnvironment(t *testing.T) {
	bp := &arch.Blueprint{Format: ir.FormatFleetBundle, Topology: arch.TopologyEnvironments}
	plan, res, err := arch.PlanPlacement(bp, nil, podinfoSpec(), arch.PlacementOptions{Tier: "apps", Environment: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if errs := validate.Default().ValidateResult(res); len(errs) > 0 {
		t.Fatalf("schema validation failed: %+v", errs)
	}
	tcs, _ := mustYAMLMap(t, fileByBase(t, plan.Files, "fleet.yaml").Content)["targetCustomizations"].([]any)
	if len(tcs) != 2 {
		t.Fatalf("expected dev customization + catch-all exclusion, got %v", tcs)
	}
	first, last := tcs[0].(map[string]any), tcs[1].(map[string]any)
	if first["name"] != "dev" || first["doNotDeploy"] == true {
		t.Fatalf("first targetCustomization should deploy to dev, got %v", first)
	}
	sel, hasSel := last["clusterSelector"].(map[string]any)
	if last["doNotDeploy"] != true || !hasSel || len(sel) != 0 {
		t.Fatalf("last targetCustomization must be a match-all doNotDeploy, got %v", last)
	}

	// HelmOp targets already restrict placement, so no exclusion entry is added.
	bp.Format = ir.FormatFleetHelmOp
	plan, _, err = arch.PlanPlacement(bp, nil, podinfoSpec(), arch.PlacementOptions{Tier: "apps", Environment: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if c := fileByBase(t, plan.Files, "helmop.yaml").Content; strings.Contains(c, "doNotDeploy") {
		t.Fatalf("HelmOp must not get a doNotDeploy target:\n%s", c)
	}
}

func TestFleetScaffoldScopesGitReposToEnvironments(t *testing.T) {
	for _, topo := range []arch.TopologyKind{arch.TopologySingleTiered, arch.TopologyEnvironments} {
		res, err := arch.Scaffold(&arch.Blueprint{Format: ir.FormatFleetBundle, Topology: topo})
		if err != nil {
			t.Fatal(err)
		}
		spec, _ := mustYAMLMap(t, fileByBase(t, res.Files, "apps-gitrepo.yaml").Content)["spec"].(map[string]any)
		targets, _ := spec["targets"].([]any)
		if topo == arch.TopologySingleTiered {
			if len(targets) != 0 {
				t.Fatalf("single-tiered GitRepo should keep Fleet default targeting, got %v", targets)
			}
			continue
		}
		var names []string
		for _, tg := range targets {
			m := tg.(map[string]any)
			names = append(names, m["name"].(string))
			ml := m["clusterSelector"].(map[string]any)["matchLabels"].(map[string]any)
			if ml["env"] != m["name"] {
				t.Fatalf("target %v should select env=%v", m, m["name"])
			}
		}
		if strings.Join(names, ",") != "dev,staging,prod" {
			t.Fatalf("GitRepo targets = %v, want dev,staging,prod", names)
		}
	}
}

func TestLintFleetTierMissingDependsOn(t *testing.T) {
	reg := formats.NewDefaultRegistry()
	for _, format := range []ir.Format{ir.FormatFleetBundle, ir.FormatFleetHelmOp} {
		t.Run(string(format), func(t *testing.T) {
			res, err := arch.Scaffold(&arch.Blueprint{Format: format, Topology: arch.TopologyEnvironments})
			if err != nil {
				t.Fatal(err)
			}
			tmp := t.TempDir()
			if _, err := export.WriteFiles(tmp, res.Files, false); err != nil {
				t.Fatal(err)
			}
			bp, err := arch.LoadBlueprint(tmp)
			if err != nil {
				t.Fatal(err)
			}

			// Placed via Sextant → carries dependsOn → clean.
			plan, _, err := arch.PlanPlacement(bp, reg, podinfoSpec(), arch.PlacementOptions{Tier: "apps"})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := arch.ExecutePlacement(tmp, plan, false); err != nil {
				t.Fatal(err)
			}
			summary, err := arch.InspectRepo(tmp, reg)
			if err != nil {
				t.Fatal(err)
			}
			if summary.HasWarnings() || summary.HasErrors() {
				t.Fatalf("placed Fleet repo should lint clean:\n%s", arch.FormatTree(summary))
			}

			// Hand-written bundle without dependsOn in apps/ → warning; in crds/ (no prerequisites) → none.
			if format == ir.FormatFleetBundle {
				writeRepoFile(t, tmp, "apps/redis/fleet.yaml", "name: redis\nhelm:\n  chart: redis\n")
				writeRepoFile(t, tmp, "crds/cert-manager-crds/fleet.yaml", "name: cert-manager-crds\nhelm:\n  chart: cert-manager\n")
			} else {
				writeRepoFile(t, tmp, "apps/redis/helmop.yaml", "apiVersion: fleet.cattle.io/v1alpha1\nkind: HelmOp\nmetadata:\n  name: redis\nspec:\n  helm:\n    chart: redis\n")
				writeRepoFile(t, tmp, "crds/cert-manager-crds/helmop.yaml", "apiVersion: fleet.cattle.io/v1alpha1\nkind: HelmOp\nmetadata:\n  name: cert-manager-crds\nspec:\n  helm:\n    chart: cert-manager\n")
			}
			summary, err = arch.InspectRepo(tmp, reg)
			if err != nil {
				t.Fatal(err)
			}
			var flagged []string
			for _, f := range summary.Findings {
				if f.Code == "FLEET_TIER_MISSING_DEPENDS_ON" {
					flagged = append(flagged, f.Path)
				}
			}
			if len(flagged) != 1 || !strings.HasPrefix(flagged[0], "apps/redis/") {
				t.Fatalf("FLEET_TIER_MISSING_DEPENDS_ON flagged %v, want only apps/redis", flagged)
			}
		})
	}
}

func TestFleetScaffoldTierMarkersAndHelmOpDelivery(t *testing.T) {
	for _, format := range []ir.Format{ir.FormatFleetBundle, ir.FormatFleetHelmOp} {
		t.Run(string(format), func(t *testing.T) {
			res, err := arch.Scaffold(&arch.Blueprint{Format: format, Topology: arch.TopologyEnvironments})
			if err != nil {
				t.Fatal(err)
			}
			byPath := map[string]string{}
			for _, f := range res.Files {
				byPath[f.Path] = f.Content
			}

			// Every tier has an always-Ready marker bundle so dependsOn selectors never match nothing.
			for _, tier := range arch.DefaultTiers() {
				doc := mustYAMLMap(t, byPath["fleet-tiers/"+tier.Name+"/fleet.yaml"])
				if labels, _ := doc["labels"].(map[string]any); labels[arch.TierLabel] != tier.Name {
					t.Fatalf("marker for %s has labels %v", tier.Name, doc["labels"])
				}
				if !strings.Contains(byPath["fleet-tiers/"+tier.Name+"/tier-marker.yaml"], "kind: ConfigMap") {
					t.Fatalf("marker for %s has no ConfigMap", tier.Name)
				}
			}
			markers := mustYAMLMap(t, byPath["clusters/fleet-gitrepos/sextant-tiers-gitrepo.yaml"])
			mSpec, _ := markers["spec"].(map[string]any)
			if mt, _ := mSpec["targets"].([]any); len(mt) != 3 {
				t.Fatalf("sextant-tiers GitRepo must target every environment, got %v", mSpec["targets"])
			}
			if !strings.Contains(byPath["clusters/fleet-gitrepos/kustomization.yaml"], "sextant-tiers-gitrepo.yaml") {
				t.Fatalf("sextant-tiers GitRepo not registered in clusters/fleet-gitrepos/kustomization.yaml")
			}

			apps := mustYAMLMap(t, byPath["clusters/fleet-gitrepos/apps-gitrepo.yaml"])
			md, _ := apps["metadata"].(map[string]any)
			spec, _ := apps["spec"].(map[string]any)
			if format == ir.FormatFleetHelmOp {
				if md["namespace"] != "fleet-local" || spec["targets"] != nil {
					t.Fatalf("HelmOp tier GitRepo must deliver to fleet-local without targets, got ns=%v targets=%v", md["namespace"], spec["targets"])
				}
			} else if md["namespace"] != "fleet-default" || spec["targets"] == nil {
				t.Fatalf("bundle tier GitRepo must live in fleet-default with env targets, got ns=%v targets=%v", md["namespace"], spec["targets"])
			}
		})
	}
}

func hasDiag(res *ir.RenderResult, code string) bool {
	for _, d := range res.Diagnostics {
		if d.Code == code {
			return true
		}
	}
	return false
}

func filesByPath(res *ir.RenderResult) map[string]string {
	m := map[string]string{}
	for _, f := range res.Files {
		m[f.Path] = f.Content
	}
	return m
}

func TestArgoEnvironmentsGetPerEnvRootApps(t *testing.T) {
	res, err := arch.Scaffold(&arch.Blueprint{Name: "acme", Format: ir.FormatArgo, Topology: arch.TopologyEnvironments})
	if err != nil {
		t.Fatal(err)
	}
	byPath := filesByPath(res)
	for _, env := range []string{"dev", "staging", "prod"} {
		root := mustYAMLMap(t, byPath["bootstrap/"+env+"/root-app.yaml"])
		md, _ := root["metadata"].(map[string]any)
		spec, _ := root["spec"].(map[string]any)
		src, _ := spec["source"].(map[string]any)
		dest, _ := spec["destination"].(map[string]any)
		if md["name"] != "acme-"+env+"-root" || src["path"] != "bootstrap/"+env || dest["namespace"] != "argocd" {
			t.Fatalf("%s root app = %v", env, root)
		}
		kust := byPath["bootstrap/"+env+"/kustomization.yaml"]
		if strings.Contains(kust, "root-app.yaml") || !strings.Contains(kust, "crds-app.yaml") {
			t.Fatalf("bootstrap/%s/kustomization.yaml must list tier apps but not the root app:\n%s", env, kust)
		}
	}
}

func TestArgoWaveTopologiesShipOptInHealthPatch(t *testing.T) {
	for _, topo := range []arch.TopologyKind{arch.TopologySingleTiered, arch.TopologyEnvironments} {
		res, err := arch.Scaffold(&arch.Blueprint{Format: ir.FormatArgo, Topology: topo})
		if err != nil {
			t.Fatal(err)
		}
		byPath := filesByPath(res)
		patch := mustYAMLMap(t, byPath["bootstrap/argocd-cm-application-health.patch.yaml"])
		data, _ := patch["data"].(map[string]any)
		lua, _ := data["resource.customizations.health.argoproj.io_Application"].(string)
		if patch["kind"] != "ConfigMap" || !strings.Contains(lua, "obj.status.health.status") {
			t.Fatalf("%s: health patch = %v", topo, patch)
		}
		for p, c := range byPath {
			if path.Base(p) == "kustomization.yaml" && strings.Contains(c, "patch.yaml") {
				t.Fatalf("%s: %s must not apply the argocd-cm patch (it would overwrite cluster settings)", topo, p)
			}
		}
		if !hasDiag(res, "ARGO_APPLICATION_HEALTH_REQUIRED") {
			t.Fatalf("%s: expected ARGO_APPLICATION_HEALTH_REQUIRED notice", topo)
		}
		if !strings.Contains(byPath["README.md"], "argocd-cm-application-health.patch.yaml") {
			t.Fatalf("%s: README must explain the health patch", topo)
		}
	}
}

func TestArgoMatrixRollingSyncOrdersTiers(t *testing.T) {
	bp := &arch.Blueprint{
		Name:     "acme",
		Format:   ir.FormatArgo,
		Topology: arch.TopologyFleetMatrix,
		Tiers: []arch.TierSpec{
			{Name: "crds", Order: 0},
			{Name: "infrastructure", Order: 1, DependsOn: []string{"crds"}},
			{Name: "observability", Order: 1, DependsOn: []string{"crds"}},
			{Name: "apps", Order: 2, DependsOn: []string{"infrastructure", "observability"}},
		},
		Environments: []arch.EnvironmentSpec{{Name: "dev"}, {Name: "prod", Cluster: "prod-eu"}},
	}
	res, err := arch.Scaffold(bp)
	if err != nil {
		t.Fatal(err)
	}
	if errs := validate.Default().ValidateResult(res); len(errs) > 0 {
		t.Fatalf("schema validation failed: %+v", errs)
	}
	byPath := filesByPath(res)
	var sets []string
	for p := range byPath {
		if strings.HasSuffix(p, "applicationset.yaml") {
			sets = append(sets, p)
		}
	}
	if len(sets) != 1 {
		t.Fatalf("rolling-sync must generate exactly one ApplicationSet, got %v", sets)
	}
	doc := mustYAMLMap(t, byPath[sets[0]])
	spec := doc["spec"].(map[string]any)
	if spec["goTemplate"] != true {
		t.Fatalf("expected goTemplate: true")
	}
	elements := spec["generators"].([]any)[0].(map[string]any)["list"].(map[string]any)["elements"].([]any)
	if len(elements) != 8 {
		t.Fatalf("expected 2 envs x 4 tiers = 8 elements, got %d", len(elements))
	}
	clusters := map[string]bool{}
	for _, e := range elements {
		clusters[e.(map[string]any)["cluster"].(string)] = true
	}
	if !clusters["dev"] || !clusters["prod-eu"] {
		t.Fatalf("elements should use env.Cluster when set, falling back to env name: %v", clusters)
	}

	strategy := spec["strategy"].(map[string]any)
	if strategy["type"] != "RollingSync" {
		t.Fatalf("strategy = %v", strategy)
	}
	var stepTiers []string
	for _, st := range strategy["rollingSync"].(map[string]any)["steps"].([]any) {
		me := st.(map[string]any)["matchExpressions"].([]any)[0].(map[string]any)
		if me["key"] != arch.TierLabel || me["operator"] != "In" {
			t.Fatalf("unexpected matchExpression %v", me)
		}
		var vals []string
		for _, v := range me["values"].([]any) {
			vals = append(vals, v.(string))
		}
		stepTiers = append(stepTiers, strings.Join(vals, "+"))
	}
	if got := strings.Join(stepTiers, " -> "); got != "crds -> infrastructure+observability -> apps" {
		t.Fatalf("RollingSync steps = %s", got)
	}

	tmpl := spec["template"].(map[string]any)
	labels := tmpl["metadata"].(map[string]any)["labels"].(map[string]any)
	if labels[arch.TierLabel] != "{{.tier}}" {
		t.Fatalf("template must label Applications with the tier so steps can select them: %v", labels)
	}
	if _, hasSync := tmpl["spec"].(map[string]any)["syncPolicy"]; hasSync {
		t.Fatalf("RollingSync manages syncing; template must not set automated syncPolicy")
	}

	patch := mustYAMLMap(t, byPath["bootstrap/argocd-cmd-params-progressive-syncs.patch.yaml"])
	if patch["data"].(map[string]any)["applicationsetcontroller.enable.progressive.syncs"] != "true" {
		t.Fatalf("progressive syncs patch = %v", patch)
	}
	if !hasDiag(res, "ARGO_PROGRESSIVE_SYNCS_REQUIRED") || hasDiag(res, "ARGO_APPLICATION_HEALTH_REQUIRED") {
		t.Fatalf("unexpected diagnostics: %+v", res.Diagnostics)
	}
	if !strings.Contains(byPath[arch.BlueprintFileName], "argoMatrixStrategy: rolling-sync") {
		t.Fatalf("blueprint should record the default strategy:\n%s", byPath[arch.BlueprintFileName])
	}
}

func TestArgoMatrixPerTierIsFlaggedAsUnordered(t *testing.T) {
	res, err := arch.Scaffold(&arch.Blueprint{Format: ir.FormatArgo, Topology: arch.TopologyFleetMatrix, ArgoMatrixStrategy: arch.ArgoMatrixPerTier})
	if err != nil {
		t.Fatal(err)
	}
	if errs := validate.Default().ValidateResult(res); len(errs) > 0 {
		t.Fatalf("schema validation failed: %+v", errs)
	}
	if !hasDiag(res, "ARGO_PER_TIER_ORDER_UNENFORCED") {
		t.Fatalf("expected ARGO_PER_TIER_ORDER_UNENFORCED warning")
	}
	tmp := t.TempDir()
	if _, err := export.WriteFiles(tmp, res.Files, false); err != nil {
		t.Fatal(err)
	}
	summary, err := arch.InspectRepo(tmp, formats.NewDefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if !findingCodes(summary)["ARGO_APPLICATIONSET_TIER_ORDER_UNENFORCED"] {
		t.Fatalf("expected ARGO_APPLICATIONSET_TIER_ORDER_UNENFORCED, got:\n%s", arch.FormatTree(summary))
	}
	if summary.HasWarnings() || summary.HasErrors() {
		t.Fatalf("per-tier repo should only carry an info finding:\n%s", arch.FormatTree(summary))
	}
}

func TestArgoMatrixStrategyParsingAndValidation(t *testing.T) {
	for raw, want := range map[string]arch.ArgoMatrixStrategy{"": arch.ArgoMatrixRollingSync, "Rolling": arch.ArgoMatrixRollingSync, "per-tier": arch.ArgoMatrixPerTier} {
		if got, err := arch.ParseArgoMatrixStrategy(raw); err != nil || got != want {
			t.Errorf("ParseArgoMatrixStrategy(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	if _, err := arch.ParseArgoMatrixStrategy("waves"); err == nil {
		t.Errorf("expected error for unknown strategy")
	}
	bp := &arch.Blueprint{Format: ir.FormatArgo, Topology: arch.TopologyFleetMatrix, ArgoMatrixStrategy: "waves"}
	bp.ApplyDefaults()
	if err := bp.Validate(); err == nil || !strings.Contains(err.Error(), "argoMatrixStrategy") {
		t.Fatalf("Validate = %v, want argoMatrixStrategy error", err)
	}
	flux := &arch.Blueprint{Format: ir.FormatFlux, Topology: arch.TopologyFleetMatrix}
	flux.ApplyDefaults()
	if flux.ArgoMatrixStrategy != "" {
		t.Fatalf("non-Argo blueprints should not get an Argo strategy default")
	}
}

// A resource-per-file repo easily exceeds convert's 200-file input cap; inspection must not.
func TestInspectRepoHandlesLargeResourcePerFileRepo(t *testing.T) {
	tmp := t.TempDir()
	if err := os.Mkdir(filepath.Join(tmp, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 450 {
		writeRepoFile(t, tmp, fmt.Sprintf("manifests/ns%d/resources/ConfigMap/cm%d.yaml", i%20, i),
			fmt.Sprintf("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm%d\n", i))
	}
	if _, err := arch.InspectRepo(tmp, formats.NewDefaultRegistry()); err != nil {
		t.Fatalf("InspectRepo on 450 files: %v", err)
	}

	_, err := arch.InspectRepoWithOptions(tmp, formats.NewDefaultRegistry(), arch.InspectOptions{
		Limits: formats.InputLimits{MaxFiles: 100},
	})
	var tooMany *formats.TooManyFilesError
	if !errors.As(err, &tooMany) || tooMany.Limit != 100 {
		t.Fatalf("expected TooManyFilesError{Limit: 100}, got %v", err)
	}
}

func TestInspectRepoRejectsWorkspaceOfRepos(t *testing.T) {
	tmp := t.TempDir()
	for _, repo := range []string{"alpha", "org/beta", "org/gamma"} {
		if err := os.MkdirAll(filepath.Join(tmp, filepath.FromSlash(repo), ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeRepoFile(t, tmp, repo+"/app.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n")
	}
	_, err := arch.InspectRepo(tmp, formats.NewDefaultRegistry())
	var ws *arch.WorkspaceError
	if !errors.As(err, &ws) {
		t.Fatalf("expected WorkspaceError, got %v", err)
	}
	if strings.Join(ws.Repos, ",") != "alpha,org/beta,org/gamma" {
		t.Fatalf("unexpected repos: %v", ws.Repos)
	}

	// Pointing at one of the repos works.
	if _, err := arch.InspectRepo(filepath.Join(tmp, "org", "beta"), formats.NewDefaultRegistry()); err != nil {
		t.Fatalf("InspectRepo on a single repo: %v", err)
	}
}
