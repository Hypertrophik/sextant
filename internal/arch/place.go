package arch

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"sextant/internal/export"
	"sextant/internal/formats"
	"sextant/internal/formats/yamlutil"
	"sextant/internal/ir"
)

// PlacementOptions controls where a workload is placed inside an architected repository.
type PlacementOptions struct {
	Tier        string
	Environment string
	RenderOpts  ir.RenderOptions
}

// KustomizeRegistration identifies a parent kustomization.yaml entry to register after writing files.
type KustomizeRegistration struct {
	KustomizationRelPath string
	ChildEntry           string
}

// PlacementPlan describes the target directory, generated files (repo-relative paths), and Kustomize updates.
type PlacementPlan struct {
	Tier          TierSpec
	Environment   string
	AppRelDir     string
	Files         []ir.GeneratedFile
	Registrations []KustomizeRegistration
}

// PlanPlacement renders spec using the repository blueprint and computes its exact repository placement.
func PlanPlacement(bp *Blueprint, reg *formats.Registry, spec *ir.DeploymentSpec, opts PlacementOptions) (*PlacementPlan, *ir.RenderResult, error) {
	if bp == nil {
		return nil, nil, fmt.Errorf("blueprint is nil")
	}
	if spec == nil {
		return nil, nil, fmt.Errorf("deployment spec is nil")
	}
	if reg == nil {
		reg = formats.NewDefaultRegistry()
	}

	copyBP := *bp
	copyBP.ApplyDefaults()
	if err := copyBP.Validate(); err != nil {
		return nil, nil, err
	}

	var tier TierSpec
	if strings.TrimSpace(opts.Tier) == "" {
		tier = copyBP.Tiers[len(copyBP.Tiers)-1]
	} else {
		var ok bool
		tier, ok = copyBP.FindTier(opts.Tier)
		if !ok {
			names := make([]string, len(copyBP.Tiers))
			for i, t := range copyBP.Tiers {
				names[i] = t.Name
			}
			return nil, nil, fmt.Errorf("unknown tier %q in blueprint (available: %s)", opts.Tier, strings.Join(names, ", "))
		}
	}

	envChoice := strings.TrimSpace(opts.Environment)
	if envChoice == "" {
		envChoice = "all"
	}

	specClone := *spec
	specClone.Annotations = maps.Clone(spec.Annotations)
	specClone.Labels = maps.Clone(spec.Labels)
	specClone.Targets = append([]ir.TargetOverride(nil), spec.Targets...)
	if specClone.ControllerNamespace == "" && copyBP.ControllerNamespace != "" {
		specClone.ControllerNamespace = copyBP.ControllerNamespace
	}

	renderOpts := opts.RenderOpts
	if renderOpts.FluxGitSourceName == "" {
		renderOpts.FluxGitSourceName = copyBP.FluxGitSourceName
	}
	if renderOpts.ArgoProject == "" {
		renderOpts.ArgoProject = copyBP.ArgoProject
	}

	if copyBP.Format == ir.FormatArgo {
		if specClone.Annotations == nil {
			specClone.Annotations = map[string]string{}
		}
		if _, exists := specClone.Annotations["argocd.argoproj.io/sync-wave"]; !exists {
			specClone.Annotations["argocd.argoproj.io/sync-wave"] = strconv.Itoa(tier.Order)
		}
	}

	if copyBP.Format == ir.FormatFleetBundle || copyBP.Format == ir.FormatFleetHelmOp {
		if !strings.EqualFold(envChoice, "all") {
			env, ok := copyBP.FindEnvironment(envChoice)
			if !ok {
				return nil, nil, unknownEnvError(&copyBP, envChoice)
			}
			specClone.Targets = []ir.TargetOverride{envTarget(env)}
			if copyBP.Format == ir.FormatFleetBundle {
				// fleet.yaml targetCustomizations only customize; the GitRepo's targets decide where a bundle
				// deploys. First match wins, so a trailing catch-all doNotDeploy confines this bundle to env.
				specClone.Targets = append(specClone.Targets, ir.TargetOverride{
					Name:        "not-" + env.Name,
					MatchAll:    true,
					DoNotDeploy: true,
				})
			}
		} else if (copyBP.Topology == TopologyEnvironments || copyBP.Topology == TopologyFleetMatrix) && len(specClone.Targets) <= 1 && len(copyBP.Environments) > 0 {
			targets := make([]ir.TargetOverride, 0, len(copyBP.Environments))
			for _, env := range copyBP.Environments {
				targets = append(targets, envTarget(env))
			}
			specClone.Targets = targets
		}

		// Tier ordering: label the bundle with its tier and wait for every bundle in each prerequisite tier.
		if specClone.Labels == nil {
			specClone.Labels = map[string]string{}
		}
		specClone.Labels[TierLabel] = tier.Name
		renderOpts.FleetDependsOnSelectors = append([]map[string]string(nil), renderOpts.FleetDependsOnSelectors...)
		for _, dep := range tier.DependsOn {
			renderOpts.FleetDependsOnSelectors = append(renderOpts.FleetDependsOnSelectors, map[string]string{TierLabel: dep})
		}
	}

	appName := ir.ToDNS1123(specClone.Name)
	var (
		appRelDir     string
		registrations []KustomizeRegistration
	)

	switch copyBP.Format {
	case ir.FormatFlux, ir.FormatArgo:
		renderOpts.IncludeKustomization = true
		renderOpts.FluxIncludeFluxKustomization = false
		if copyBP.Topology == TopologySingleTiered {
			if !strings.EqualFold(envChoice, "all") {
				if _, ok := copyBP.FindEnvironment(envChoice); !ok {
					return nil, nil, unknownEnvError(&copyBP, envChoice)
				}
			}
			appRelDir = path.Join(tier.Name, appName)
			registrations = []KustomizeRegistration{{
				KustomizationRelPath: path.Join(tier.Name, "kustomization.yaml"),
				ChildEntry:           appName,
			}}
		} else {
			if strings.EqualFold(envChoice, "all") {
				appRelDir = path.Join(tier.Name, "base", appName)
				registrations = []KustomizeRegistration{{
					KustomizationRelPath: path.Join(tier.Name, "base", "kustomization.yaml"),
					ChildEntry:           appName,
				}}
			} else {
				env, ok := copyBP.FindEnvironment(envChoice)
				if !ok {
					return nil, nil, unknownEnvError(&copyBP, envChoice)
				}
				envChoice = env.Name
				appRelDir = path.Join(tier.Name, "overlays", env.Name, appName)
				registrations = []KustomizeRegistration{{
					KustomizationRelPath: path.Join(tier.Name, "overlays", env.Name, "kustomization.yaml"),
					ChildEntry:           appName,
				}}
			}
		}

	case ir.FormatFleetBundle:
		if !strings.EqualFold(envChoice, "all") {
			env, ok := copyBP.FindEnvironment(envChoice)
			if !ok {
				return nil, nil, unknownEnvError(&copyBP, envChoice)
			}
			envChoice = env.Name
		}
		appRelDir = path.Join(tier.Name, appName)
		renderOpts.FleetBundlePath = appRelDir
		renderOpts.FleetIncludeGitRepo = false

	case ir.FormatFleetHelmOp:
		if !strings.EqualFold(envChoice, "all") {
			env, ok := copyBP.FindEnvironment(envChoice)
			if !ok {
				return nil, nil, unknownEnvError(&copyBP, envChoice)
			}
			envChoice = env.Name
		}
		appRelDir = path.Join(tier.Name, appName)
		renderOpts.IncludeKustomization = true
		registrations = []KustomizeRegistration{{
			KustomizationRelPath: path.Join(tier.Name, "kustomization.yaml"),
			ChildEntry:           appName,
		}}
	}

	adapter, err := reg.Get(copyBP.Format)
	if err != nil {
		return nil, nil, err
	}
	res, err := adapter.Render(&specClone, renderOpts)
	if err != nil {
		return nil, res, err
	}

	placedFiles := make([]ir.GeneratedFile, 0, len(res.Files))
	for _, f := range res.Files {
		placedFiles = append(placedFiles, ir.GeneratedFile{
			Path:      path.Join(appRelDir, f.Path),
			Content:   f.Content,
			SchemaKey: f.SchemaKey,
		})
	}

	plan := &PlacementPlan{
		Tier:          tier,
		Environment:   envChoice,
		AppRelDir:     filepath.FromSlash(appRelDir),
		Files:         placedFiles,
		Registrations: registrations,
	}
	return plan, res, nil
}

// ExecutePlacement writes planned manifest files inside repoRoot and updates parent kustomization.yaml files.
func ExecutePlacement(repoRoot string, plan *PlacementPlan, overwrite bool) ([]export.WriteReport, []string, error) {
	if plan == nil {
		return nil, nil, fmt.Errorf("placement plan is nil")
	}
	if len(plan.Registrations) > 0 {
		if _, statErr := os.Stat(repoRoot); statErr == nil {
			dirRoot, openErr := os.OpenRoot(repoRoot)
			if openErr != nil {
				return nil, nil, fmt.Errorf("open repository root %s: %w", repoRoot, openErr)
			}
			for _, reg := range plan.Registrations {
				relKust := filepath.FromSlash(reg.KustomizationRelPath)
				fi, lstatErr := dirRoot.Lstat(relKust)
				if lstatErr == nil {
					if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
						_ = dirRoot.Close()
						return nil, nil, fmt.Errorf("refusing to register through symlink or non-regular file %s", filepath.Join(repoRoot, relKust))
					}
				} else if !errors.Is(lstatErr, os.ErrNotExist) {
					_ = dirRoot.Close()
					return nil, nil, fmt.Errorf("inspect parent kustomization %s: %w", filepath.Join(repoRoot, relKust), lstatErr)
				}
			}
			_ = dirRoot.Close()
		}
	}
	reports, err := export.WriteFiles(repoRoot, plan.Files, overwrite)
	if err != nil {
		return nil, nil, err
	}

	var updatedKust []string
	for _, reg := range plan.Registrations {
		kustAbs := filepath.Join(repoRoot, filepath.FromSlash(reg.KustomizationRelPath))
		if _, statErr := os.Stat(kustAbs); os.IsNotExist(statErr) {
			emptyContent, buildErr := yamlutil.BuildKustomizationYAML([]string{})
			if buildErr != nil {
				return reports, updatedKust, buildErr
			}
			if _, writeErr := export.WriteFiles(repoRoot, []ir.GeneratedFile{{
				Path:    reg.KustomizationRelPath,
				Content: emptyContent,
			}}, false); writeErr != nil {
				return reports, updatedKust, writeErr
			}
		}
		added, regErr := export.RegisterInParentKustomization(kustAbs, reg.ChildEntry)
		if regErr != nil {
			return reports, updatedKust, regErr
		}
		if added {
			updatedKust = append(updatedKust, kustAbs)
		}
	}
	return reports, updatedKust, nil
}

// TierLabel is the label Sextant puts on Fleet bundles (fleet.yaml `labels`, HelmOp `spec.labels`) and on
// Argo CD Applications generated by RollingSync ApplicationSets to identify their reconciliation tier.
const TierLabel = "sextant.io/tier"

// envTarget converts a blueprint environment into a Fleet target, preferring label selectors over cluster names.
func envTarget(env EnvironmentSpec) ir.TargetOverride {
	t := ir.TargetOverride{Name: env.Name}
	switch {
	case len(env.Labels) > 0:
		t.ClusterSelector = maps.Clone(env.Labels)
	case env.Cluster != "":
		t.ClusterName = env.Cluster
	default:
		t.ClusterName = env.Name
	}
	return t
}

func unknownEnvError(bp *Blueprint, env string) error {
	names := make([]string, len(bp.Environments))
	for i, e := range bp.Environments {
		names[i] = e.Name
	}
	return fmt.Errorf("unknown environment %q in blueprint (available: all, %s)", env, strings.Join(names, ", "))
}
