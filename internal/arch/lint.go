package arch

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"sextant/internal/formats"
	"sextant/internal/formats/yamlutil"
	"sextant/internal/ir"
	"sextant/internal/sources"
)

// LintFinding describes a structural anti-pattern or layout issue found in a GitOps repository.
type LintFinding struct {
	Severity   ir.Severity `json:"severity"`
	Code       string      `json:"code"`
	Path       string      `json:"path,omitempty"`
	Message    string      `json:"message"`
	Suggestion string      `json:"suggestion,omitempty"`
}

// String formats a lint finding cleanly on one line with terminal control sequences stripped.
func (f LintFinding) String() string {
	loc := ""
	if f.Path != "" {
		loc = " (" + f.Path + ")"
	}
	msg := fmt.Sprintf("[%s] %s%s: %s", f.Severity, f.Code, loc, f.Message)
	if f.Suggestion != "" {
		msg += " -> " + f.Suggestion
	}
	return sources.SanitizeTerminalText(msg, false)
}

// DiscoveredWorkload summarizes a workload or GitOps sync entrypoint found on disk.
type DiscoveredWorkload struct {
	Kind       string
	Name       string
	Dir        string
	FilePath   string
	IsSyncRoot bool
	SyncPath   string
	SyncWave   string
	DependsOn  []string
}

// RepoSummary captures the blueprint, discovered resources, and layout lint findings for a repository.
type RepoSummary struct {
	RootDir   string
	Blueprint *Blueprint
	Workloads []DiscoveredWorkload
	Findings  []LintFinding
}

// HasErrors returns true if any lint finding has error severity.
func (r *RepoSummary) HasErrors() bool {
	if r == nil {
		return false
	}
	for _, f := range r.Findings {
		if f.Severity == ir.SeverityError {
			return true
		}
	}
	return false
}

// HasWarnings returns true if any warning, lossy, or error finding is present.
func (r *RepoSummary) HasWarnings() bool {
	if r == nil {
		return false
	}
	for _, f := range r.Findings {
		if f.Severity == ir.SeverityWarning || f.Severity == ir.SeverityLossy || f.Severity == ir.SeverityError {
			return true
		}
	}
	return false
}

type kustMeta struct {
	dir       string
	filePath  string
	resources map[string]struct{}
}

type fluxKustEntry struct {
	filePath  string
	dir       string
	name      string
	syncPath  string
	dependsOn []string
}

type argoAppEntry struct {
	filePath string
	dir      string
	kind     string
	name     string
	syncPath string
	chart    string
	syncWave string
	// rollingSync is true for an ApplicationSet whose spec.strategy.type is RollingSync.
	rollingSync bool
}

type fleetBundleEntry struct {
	filePath     string
	name         string
	hasDependsOn bool
}

type fleetGitRepoEntry struct {
	filePath        string
	targetNamespace string
}

type workloadInstance struct {
	key  string // "<kind>:<name>"
	dir  string
	file string
}

// DefaultInspectLimits bounds repository inspection. A real GitOps repo can hold thousands of
// one-resource-per-file manifests, so these are far looser than formats.DefaultInputLimits; the
// walk streams files, so memory stays proportional to one file at a time.
var DefaultInspectLimits = formats.InputLimits{
	MaxFiles:      20000,
	MaxFileBytes:  10 << 20,
	MaxTotalBytes: 512 << 20,
}

// InspectOptions tunes InspectRepoWithOptions. Zero-valued Limits fields fall back to DefaultInspectLimits.
type InspectOptions struct {
	Limits formats.InputLimits
}

// WorkspaceError reports an inspection target that is not itself a repository but holds several.
type WorkspaceError struct {
	Root  string
	Repos []string // root-relative, slash-separated
}

func (e *WorkspaceError) Error() string {
	shown := e.Repos
	more := ""
	if len(shown) > 5 {
		shown = shown[:5]
		more = ", …"
	}
	return fmt.Sprintf("%s is not a repository but contains %d git repositories (%s%s); inspect one of them, e.g. %s",
		e.Root, len(e.Repos), strings.Join(shown, ", "), more, path.Join(filepath.ToSlash(e.Root), e.Repos[0]))
}

// InspectRepo scans rootDir for GitOps manifests, summarizes its layout, and evaluates anti-pattern lint rules.
func InspectRepo(rootDir string, reg *formats.Registry) (*RepoSummary, error) {
	return InspectRepoWithOptions(rootDir, reg, InspectOptions{})
}

// findNestedRepos returns root-relative directories (up to two levels deep) that contain a .git
// entry, or nil when root itself is a git repository. Symlinks and hidden directories are skipped.
func findNestedRepos(root string) []string {
	if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		return nil
	}
	const maxEntries = 2000
	seen := 0
	var repos []string
	var visit func(dir, rel string, depth int)
	visit = func(dir, rel string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if seen++; seen > maxEntries {
				return
			}
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			childDir := filepath.Join(dir, e.Name())
			childRel := path.Join(rel, e.Name())
			if _, err := os.Lstat(filepath.Join(childDir, ".git")); err == nil {
				repos = append(repos, childRel)
				continue
			}
			if depth < 2 {
				visit(childDir, childRel, depth+1)
			}
		}
	}
	visit(root, "", 1)
	return repos
}

// InspectRepoWithOptions is InspectRepo with configurable scan limits.
func InspectRepoWithOptions(rootDir string, reg *formats.Registry, opts InspectOptions) (*RepoSummary, error) {
	lim := opts.Limits
	if lim.MaxFiles <= 0 {
		lim.MaxFiles = DefaultInspectLimits.MaxFiles
	}
	if lim.MaxFileBytes <= 0 {
		lim.MaxFileBytes = DefaultInspectLimits.MaxFileBytes
	}
	if lim.MaxTotalBytes <= 0 {
		lim.MaxTotalBytes = DefaultInspectLimits.MaxTotalBytes
	}
	if reg == nil {
		reg = formats.NewDefaultRegistry()
	}
	trimmed := strings.TrimSpace(rootDir)
	if trimmed == "" {
		trimmed = "."
	}
	summary := &RepoSummary{RootDir: trimmed}

	bpPath := filepath.Join(trimmed, BlueprintFileName)
	if _, lstatErr := os.Lstat(bpPath); lstatErr == nil {
		bp, bpErr := LoadBlueprint(trimmed)
		if bpErr != nil {
			summary.Findings = append(summary.Findings, LintFinding{
				Severity:   ir.SeverityError,
				Code:       "BLUEPRINT_INVALID",
				Path:       BlueprintFileName,
				Message:    bpErr.Error(),
				Suggestion: "Use a regular, valid .sextant.yaml file at the repository root (symlinks are rejected).",
			})
		} else {
			summary.Blueprint = bp
		}
	}

	if summary.Blueprint == nil && !summary.HasErrors() {
		if repos := findNestedRepos(trimmed); len(repos) > 1 {
			return nil, &WorkspaceError{Root: trimmed, Repos: repos}
		}
	}

	symlinkCount := 0
	onSymlink := func(rel string) {
		if rel == BlueprintFileName {
			return
		}
		ext := strings.ToLower(path.Ext(rel))
		if ext != ".yaml" && ext != ".yml" && ext != "" {
			return
		}
		symlinkCount++
		if symlinkCount <= 50 {
			summary.Findings = append(summary.Findings, LintFinding{
				Severity:   ir.SeverityWarning,
				Code:       "SYMLINK_MANIFEST_IGNORED",
				Path:       rel,
				Message:    fmt.Sprintf("Symlink %q is ignored by repository scanning and export registration.", rel),
				Suggestion: "Replace symlinked manifests or overlays with regular files/directories.",
			})
		}
	}

	kustByDir := map[string]kustMeta{}
	dirWorkloads := map[string][]DiscoveredWorkload{}
	var fluxKusts []fluxKustEntry
	var argoApps []argoAppEntry
	var fleetGitRepos []fleetGitRepoEntry
	var fleetBundles []fleetBundleEntry
	hasFleetYAMLDefaultNS := false

	workloadLocations := map[string][]workloadInstance{}
	baseWorkloads := map[string]bool{} // "<name>" in a */base/<name> or base/<name> path

	walkErr := formats.WalkInputFiles(trimmed, formats.WalkOptions{Limits: lim, OnSymlink: onSymlink}, func(f ir.InputFile) error {
		relPath := filepath.ToSlash(f.Path)
		dir := path.Dir(relPath)
		baseName := path.Base(relPath)
		if baseName == BlueprintFileName {
			return nil
		}

		docs, splitErr := yamlutil.SplitYAMLDocuments(f.Content)
		if splitErr != nil {
			summary.Findings = append(summary.Findings, LintFinding{
				Severity: ir.SeverityWarning,
				Code:     "YAML_PARSE_ERROR",
				Path:     relPath,
				Message:  splitErr.Error(),
			})
			return nil
		}

		for _, doc := range docs {
			apiVersion := yamlutil.GetString(doc, "apiVersion")
			kind := yamlutil.GetString(doc, "kind")
			md, _ := yamlutil.GetMap(doc, "metadata")
			name := yamlutil.GetString(md, "name")
			spec, _ := yamlutil.GetMap(doc, "spec")

			// 1. Kustomize kustomization.yaml
			if (apiVersion == "kustomize.config.k8s.io/v1beta1" && kind == "Kustomization") ||
				(baseName == "kustomization.yaml" || baseName == "kustomization.yml") {
				resList := yamlutil.GetStringSlice(doc, "resources")
				resSet := make(map[string]struct{}, len(resList))
				for _, item := range resList {
					resSet[normalizeKustResource(item)] = struct{}{}
				}
				kustByDir[dir] = kustMeta{
					dir:       dir,
					filePath:  relPath,
					resources: resSet,
				}
				continue
			}

			// 2. Flux Kustomization (sync controller CRD)
			if strings.HasPrefix(apiVersion, "kustomize.toolkit.fluxcd.io/") && kind == "Kustomization" {
				syncPath := normalizeRepoRelPath(yamlutil.GetString(spec, "path"))
				var deps []string
				for _, rawDep := range yamlutil.GetSlice(spec, "dependsOn") {
					if dm, ok := rawDep.(map[string]any); ok {
						if dn := yamlutil.GetString(dm, "name"); dn != "" {
							deps = append(deps, dn)
						}
					}
				}
				fluxKusts = append(fluxKusts, fluxKustEntry{
					filePath:  relPath,
					dir:       dir,
					name:      name,
					syncPath:  syncPath,
					dependsOn: deps,
				})
				summary.Workloads = append(summary.Workloads, DiscoveredWorkload{
					Kind:       "FluxKustomization",
					Name:       name,
					Dir:        dir,
					FilePath:   relPath,
					IsSyncRoot: true,
					SyncPath:   syncPath,
					DependsOn:  deps,
				})
				continue
			}

			// 3. Rancher Fleet fleet.yaml
			if baseName == "fleet.yaml" {
				fleetName := yamlutil.GetString(doc, "name")
				if fleetName == "" {
					fleetName = path.Base(dir)
				}
				if yamlutil.GetString(doc, "defaultNamespace") != "" {
					hasFleetYAMLDefaultNS = true
				}
				fleetBundles = append(fleetBundles, fleetBundleEntry{
					filePath:     relPath,
					name:         fleetName,
					hasDependsOn: len(yamlutil.GetSlice(doc, "dependsOn")) > 0,
				})
				w := DiscoveredWorkload{
					Kind:     "FleetBundle",
					Name:     fleetName,
					Dir:      dir,
					FilePath: relPath,
				}
				summary.Workloads = append(summary.Workloads, w)
				dirWorkloads[dir] = append(dirWorkloads[dir], w)
				recordWorkloadLoc(workloadLocations, baseWorkloads, "FleetBundle:"+fleetName, fleetName, dir, relPath)
				continue
			}

			// 4. Rancher Fleet GitRepo
			if strings.HasPrefix(apiVersion, "fleet.cattle.io/") && kind == "GitRepo" {
				tns := yamlutil.GetString(spec, "targetNamespace")
				fleetGitRepos = append(fleetGitRepos, fleetGitRepoEntry{
					filePath:        relPath,
					targetNamespace: tns,
				})
				summary.Workloads = append(summary.Workloads, DiscoveredWorkload{
					Kind:       "FleetGitRepo",
					Name:       name,
					Dir:        dir,
					FilePath:   relPath,
					IsSyncRoot: true,
					SyncPath:   strings.Join(yamlutil.GetStringSlice(spec, "paths"), ", "),
				})
				continue
			}

			// 5. Flux HelmRelease
			if strings.HasPrefix(apiVersion, "helm.toolkit.fluxcd.io/") && kind == "HelmRelease" {
				w := DiscoveredWorkload{
					Kind:     "HelmRelease",
					Name:     name,
					Dir:      dir,
					FilePath: relPath,
				}
				summary.Workloads = append(summary.Workloads, w)
				dirWorkloads[dir] = append(dirWorkloads[dir], w)
				recordWorkloadLoc(workloadLocations, baseWorkloads, "HelmRelease:"+name, name, dir, relPath)
				continue
			}

			// 6. Rancher Fleet HelmOp
			if strings.HasPrefix(apiVersion, "fleet.cattle.io/") && kind == "HelmOp" {
				fleetBundles = append(fleetBundles, fleetBundleEntry{
					filePath:     relPath,
					name:         name,
					hasDependsOn: len(yamlutil.GetSlice(spec, "dependsOn")) > 0,
				})
				w := DiscoveredWorkload{
					Kind:     "HelmOp",
					Name:     name,
					Dir:      dir,
					FilePath: relPath,
				}
				summary.Workloads = append(summary.Workloads, w)
				dirWorkloads[dir] = append(dirWorkloads[dir], w)
				recordWorkloadLoc(workloadLocations, baseWorkloads, "HelmOp:"+name, name, dir, relPath)
				continue
			}

			// 7. Argo CD Application / ApplicationSet
			if strings.HasPrefix(apiVersion, "argoproj.io/") && (kind == "Application" || kind == "ApplicationSet") {
				var syncPath, chart, syncWave string
				rolling := false
				if kind == "Application" {
					ann, _ := yamlutil.GetMap(md, "annotations")
					syncWave = yamlutil.GetString(ann, "argocd.argoproj.io/sync-wave")
					if src, ok := yamlutil.GetMap(spec, "source"); ok {
						syncPath = yamlutil.GetString(src, "path")
						chart = yamlutil.GetString(src, "chart")
					}
				} else {
					if strat, ok := yamlutil.GetMap(spec, "strategy"); ok {
						rolling = yamlutil.GetString(strat, "type") == "RollingSync"
					}
					if tpl, ok := yamlutil.GetMap(spec, "template"); ok {
						if tmd, ok := yamlutil.GetMap(tpl, "metadata"); ok {
							tann, _ := yamlutil.GetMap(tmd, "annotations")
							syncWave = yamlutil.GetString(tann, "argocd.argoproj.io/sync-wave")
						}
						if tspec, ok := yamlutil.GetMap(tpl, "spec"); ok {
							if src, ok := yamlutil.GetMap(tspec, "source"); ok {
								syncPath = yamlutil.GetString(src, "path")
								chart = yamlutil.GetString(src, "chart")
							}
						}
					}
				}

				isSyncRoot := isBootstrapDir(dir) && chart == ""
				argoApps = append(argoApps, argoAppEntry{
					filePath:    relPath,
					dir:         dir,
					kind:        kind,
					name:        name,
					syncPath:    normalizeRepoRelPath(syncPath),
					chart:       chart,
					syncWave:    syncWave,
					rollingSync: rolling,
				})
				w := DiscoveredWorkload{
					Kind:       kind,
					Name:       name,
					Dir:        dir,
					FilePath:   relPath,
					IsSyncRoot: isSyncRoot,
					SyncPath:   syncPath,
					SyncWave:   syncWave,
				}
				summary.Workloads = append(summary.Workloads, w)
				if !isSyncRoot {
					dirWorkloads[dir] = append(dirWorkloads[dir], w)
					recordWorkloadLoc(workloadLocations, baseWorkloads, kind+":"+name, name, dir, relPath)
				}
			}
		}
		return nil
	})
	if walkErr != nil {
		// A repo with no YAML yet is still worth reporting when a blueprint or symlink finding exists.
		if !errors.Is(walkErr, formats.ErrNoInputFiles) || (summary.Blueprint == nil && len(summary.Findings) == 0) {
			return nil, walkErr
		}
		return summary, nil
	}

	// Rule 1: FLAT_MONOREPO_SPRAWL
	for dir, list := range dirWorkloads {
		distinct := map[string]struct{}{}
		for _, w := range list {
			distinct[w.Kind+":"+w.Name] = struct{}{}
		}
		if len(distinct) > 1 {
			summary.Findings = append(summary.Findings, LintFinding{
				Severity:   ir.SeverityWarning,
				Code:       "FLAT_MONOREPO_SPRAWL",
				Path:       dir,
				Message:    fmt.Sprintf("Directory %q mixes %d distinct workloads in a single folder.", dir, len(distinct)),
				Suggestion: "Isolate each workload into its own <tier>/<app>/ or <tier>/base/<app>/ directory.",
			})
		}
	}

	// Rule 2: FLUX_KUSTOMIZATION_SELF_REFERENCED
	for _, fk := range fluxKusts {
		targetDir := fk.syncPath
		if targetDir == "" {
			targetDir = "."
		}
		selfDir := fk.dir == targetDir
		referencedInTargetKust := false
		if km, ok := kustByDir[targetDir]; ok {
			base := path.Base(fk.filePath)
			if _, ok := km.resources[base]; ok {
				referencedInTargetKust = true
			}
			relFromTarget := strings.TrimPrefix(path.Clean(fk.filePath), targetDir+"/")
			if _, ok := km.resources[relFromTarget]; ok {
				referencedInTargetKust = true
			}
		}
		if selfDir || referencedInTargetKust {
			summary.Findings = append(summary.Findings, LintFinding{
				Severity:   ir.SeverityError,
				Code:       "FLUX_KUSTOMIZATION_SELF_REFERENCED",
				Path:       fk.filePath,
				Message:    fmt.Sprintf("Flux Kustomization %q reconciles path %q which includes or references itself.", fk.name, fk.syncPath),
				Suggestion: "Move Flux Kustomization CRDs to clusters/<env>/<tier>.yaml pointing at ./<tier>/... instead.",
			})
		}
	}

	// Rule 3: ORPHAN_WORKLOAD_DIR
	checkedOrphans := map[string]struct{}{}
	checkChild := func(childDir string) {
		if childDir == "." || childDir == "" {
			return
		}
		parentDir := path.Dir(childDir)
		km, hasParentKust := kustByDir[parentDir]
		if !hasParentKust {
			return
		}
		childName := path.Base(childDir)
		if _, listed := km.resources[childName]; listed {
			return
		}
		if _, seen := checkedOrphans[childDir]; seen {
			return
		}
		checkedOrphans[childDir] = struct{}{}
		summary.Findings = append(summary.Findings, LintFinding{
			Severity:   ir.SeverityWarning,
			Code:       "ORPHAN_WORKLOAD_DIR",
			Path:       childDir,
			Message:    fmt.Sprintf("Directory %q is not listed in parent %s resources.", childDir, km.filePath),
			Suggestion: fmt.Sprintf("Add %q to %s resources.", childName, km.filePath),
		})
	}
	for dir := range dirWorkloads {
		checkChild(dir)
	}
	for dir := range kustByDir {
		checkChild(dir)
	}

	// Rule 4: MISSING_TIER_DEPENDENCY_ORDER
	fluxByDir := map[string][]fluxKustEntry{}
	for _, fk := range fluxKusts {
		fluxByDir[fk.dir] = append(fluxByDir[fk.dir], fk)
	}
	for dir, entries := range fluxByDir {
		if len(entries) > 1 {
			hasDeps := false
			for _, e := range entries {
				if len(e.dependsOn) > 0 {
					hasDeps = true
					break
				}
			}
			if !hasDeps {
				summary.Findings = append(summary.Findings, LintFinding{
					Severity:   ir.SeverityWarning,
					Code:       "MISSING_TIER_DEPENDENCY_ORDER",
					Path:       dir,
					Message:    fmt.Sprintf("Directory %q defines %d Flux Kustomizations without any spec.dependsOn ordering.", dir, len(entries)),
					Suggestion: "Add spec.dependsOn between tiers (e.g. apps -> infrastructure -> crds) to prevent CRD/controller race conditions.",
				})
			}
		}
	}

	argoBootByDir := map[string][]argoAppEntry{}
	for _, app := range argoApps {
		if !isBootstrapDir(app.dir) || app.chart != "" {
			continue
		}
		// Exclude root App-of-Apps pointing at the bootstrap dir itself.
		if app.syncPath == app.dir || app.syncPath == "bootstrap" {
			continue
		}
		argoBootByDir[app.dir] = append(argoBootByDir[app.dir], app)
	}
	for dir, entries := range argoBootByDir {
		if len(entries) > 1 {
			hasWave := false
			for _, e := range entries {
				if e.syncWave != "" {
					hasWave = true
					break
				}
			}
			if !hasWave {
				summary.Findings = append(summary.Findings, LintFinding{
					Severity:   ir.SeverityWarning,
					Code:       "MISSING_TIER_DEPENDENCY_ORDER",
					Path:       dir,
					Message:    fmt.Sprintf("Directory %q defines %d Argo CD bootstrap manifests without argocd.argoproj.io/sync-wave ordering.", dir, len(entries)),
					Suggestion: "Annotate tier Applications with argocd.argoproj.io/sync-wave (0, 1, 2...).",
				})
			}
		}
	}

	// Rule 7: FLUX_BOOTSTRAP_EXCLUDED — a kustomization.yaml next to a `flux bootstrap` flux-system/ dir
	// replaces kustomize-controller's auto-generated build, so it must list flux-system explicitly.
	for dir, km := range kustByDir {
		if _, listed := km.resources["flux-system"]; listed {
			continue
		}
		fsDir := filepath.Join(trimmed, filepath.FromSlash(dir), "flux-system")
		if fi, statErr := os.Lstat(fsDir); statErr != nil || !fi.IsDir() {
			continue
		}
		summary.Findings = append(summary.Findings, LintFinding{
			Severity:   ir.SeverityError,
			Code:       "FLUX_BOOTSTRAP_EXCLUDED",
			Path:       km.filePath,
			Message:    fmt.Sprintf("%s does not list the sibling flux-system/ directory, so Flux stops managing its own components.", km.filePath),
			Suggestion: "Delete the file so kustomize-controller builds the whole directory, or add \"flux-system\" to its resources.",
		})
	}

	// Rule 8: FLEET_TIER_MISSING_DEPENDS_ON — Fleet has no GitRepo-level ordering, so a bundle in a tier that
	// depends on earlier tiers must declare dependsOn itself (see PlanPlacement's sextant.io/tier selectors).
	if bp := summary.Blueprint; bp != nil && (bp.Format == ir.FormatFleetBundle || bp.Format == ir.FormatFleetHelmOp) {
		for _, fb := range fleetBundles {
			tierName, _, _ := strings.Cut(fb.filePath, "/")
			tier, ok := bp.FindTier(tierName)
			if !ok || len(tier.DependsOn) == 0 || fb.hasDependsOn {
				continue
			}
			summary.Findings = append(summary.Findings, LintFinding{
				Severity:   ir.SeverityWarning,
				Code:       "FLEET_TIER_MISSING_DEPENDS_ON",
				Path:       fb.filePath,
				Message:    fmt.Sprintf("Fleet bundle %q is in tier %q (dependsOn: %s) but declares no dependsOn, so Fleet may deploy it before its prerequisites.", fb.name, tier.Name, strings.Join(tier.DependsOn, ", ")),
				Suggestion: fmt.Sprintf("Add dependsOn: [{selector: {matchLabels: {%s: %s}}}] (re-place it with `sextant generate --tier %s`).", TierLabel, tier.DependsOn[0], tier.Name),
			})
		}
	}

	// Rule 9: ARGO_APPLICATIONSET_TIER_ORDER_UNENFORCED — ApplicationSets ignore sync waves, so several tier
	// ApplicationSets without RollingSync reconcile in parallel.
	appSetsByDir := map[string][]argoAppEntry{}
	for _, app := range argoApps {
		if app.kind == "ApplicationSet" && isBootstrapDir(app.dir) {
			appSetsByDir[app.dir] = append(appSetsByDir[app.dir], app)
		}
	}
	for dir, sets := range appSetsByDir {
		if len(sets) < 2 || slices.ContainsFunc(sets, func(a argoAppEntry) bool { return a.rollingSync }) {
			continue
		}
		summary.Findings = append(summary.Findings, LintFinding{
			Severity:   ir.SeverityInfo,
			Code:       "ARGO_APPLICATIONSET_TIER_ORDER_UNENFORCED",
			Path:       dir,
			Message:    fmt.Sprintf("Directory %q has %d ApplicationSets and none uses RollingSync; ApplicationSets ignore sync waves, so tiers reconcile in parallel.", dir, len(sets)),
			Suggestion: "Generate one ApplicationSet with spec.strategy.type: RollingSync steps per tier (sextant arch init --argo-matrix-strategy rolling-sync).",
		})
	}

	// Rule 5: FLEET_GITREPO_NAMESPACE_LOCK
	if hasFleetYAMLDefaultNS {
		for _, gr := range fleetGitRepos {
			if gr.targetNamespace != "" {
				summary.Findings = append(summary.Findings, LintFinding{
					Severity:   ir.SeverityWarning,
					Code:       "FLEET_GITREPO_NAMESPACE_LOCK",
					Path:       gr.filePath,
					Message:    fmt.Sprintf("Fleet GitRepo sets spec.targetNamespace %q alongside fleet.yaml defaultNamespace.", gr.targetNamespace),
					Suggestion: "Remove spec.targetNamespace from GitRepo so cluster-scoped resources (CRDs, ClusterRoles) are not rejected.",
				})
			}
		}
	}

	// Rule 6: DUPLICATE_ENVIRONMENT_MANIFEST
	for key, locs := range workloadLocations {
		uniqueDirs := map[string]struct{}{}
		for _, loc := range locs {
			uniqueDirs[loc.dir] = struct{}{}
		}
		if len(uniqueDirs) > 1 {
			_, name, _ := strings.Cut(key, ":")
			if !baseWorkloads[name] {
				dirs := make([]string, 0, len(uniqueDirs))
				for d := range uniqueDirs {
					dirs = append(dirs, d)
				}
				sort.Strings(dirs)
				summary.Findings = append(summary.Findings, LintFinding{
					Severity:   ir.SeverityInfo,
					Code:       "DUPLICATE_ENVIRONMENT_MANIFEST",
					Path:       strings.Join(dirs, ", "),
					Message:    fmt.Sprintf("Workload %q is duplicated across %d directories (%s) without a shared base.", key, len(dirs), strings.Join(dirs, ", ")),
					Suggestion: "Extract common manifests into <tier>/base/" + name + " and keep per-environment diffs thin.",
				})
			}
		}
	}

	sort.Slice(summary.Findings, func(i, j int) bool {
		if summary.Findings[i].Severity != summary.Findings[j].Severity {
			return severityRank(summary.Findings[i].Severity) < severityRank(summary.Findings[j].Severity)
		}
		if summary.Findings[i].Code != summary.Findings[j].Code {
			return summary.Findings[i].Code < summary.Findings[j].Code
		}
		return summary.Findings[i].Path < summary.Findings[j].Path
	})

	sort.Slice(summary.Workloads, func(i, j int) bool {
		return summary.Workloads[i].FilePath < summary.Workloads[j].FilePath
	})

	return summary, nil
}

func severityRank(s ir.Severity) int {
	switch s {
	case ir.SeverityError:
		return 0
	case ir.SeverityWarning:
		return 1
	case ir.SeverityLossy:
		return 2
	default:
		return 3
	}
}

func normalizeKustResource(item string) string {
	trimmed := strings.TrimSpace(item)
	trimmed = strings.TrimPrefix(trimmed, "./")
	trimmed = strings.TrimSuffix(trimmed, "/")
	if trimmed == "" {
		return "."
	}
	return path.Clean(trimmed)
}

func normalizeRepoRelPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	cleaned := path.Clean(trimmed)
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "" {
		return "."
	}
	return cleaned
}

func isBootstrapDir(dir string) bool {
	return dir == "bootstrap" || strings.HasPrefix(dir, "bootstrap/")
}

func recordWorkloadLoc(locs map[string][]workloadInstance, baseWorkloads map[string]bool, key, name, dir, filePath string) {
	if name == "" {
		return
	}
	locs[key] = append(locs[key], workloadInstance{key: key, dir: dir, file: filePath})

	parts := strings.Split(dir, "/")
	for i := 0; i < len(parts)-1; i++ {
		if parts[i] == "base" {
			baseWorkloads[name] = true
			break
		}
	}
}
