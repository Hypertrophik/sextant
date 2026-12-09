package arch

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"sextant/internal/formats/yamlutil"
	"sextant/internal/ir"
)

type objectMeta struct {
	Name        string            `yaml:"name"`
	Namespace   string            `yaml:"namespace,omitempty"`
	Labels      map[string]string `yaml:"labels,omitempty"`
	Annotations map[string]string `yaml:"annotations,omitempty"`
	Finalizers  []string          `yaml:"finalizers,omitempty"`
}

type fluxKustDoc struct {
	APIVersion string       `yaml:"apiVersion"`
	Kind       string       `yaml:"kind"`
	Metadata   objectMeta   `yaml:"metadata"`
	Spec       fluxKustSpec `yaml:"spec"`
}

type fluxKustSpec struct {
	Interval  string            `yaml:"interval"`
	Path      string            `yaml:"path"`
	Prune     bool              `yaml:"prune"`
	Wait      *bool             `yaml:"wait,omitempty"`
	SourceRef fluxKustSourceRef `yaml:"sourceRef"`
	DependsOn []fluxKustDepends `yaml:"dependsOn,omitempty"`
}

type fluxKustSourceRef struct {
	Kind string `yaml:"kind"`
	Name string `yaml:"name"`
}

type fluxKustDepends struct {
	Name string `yaml:"name"`
}

type argoAppDoc struct {
	APIVersion string      `yaml:"apiVersion"`
	Kind       string      `yaml:"kind"`
	Metadata   objectMeta  `yaml:"metadata"`
	Spec       argoAppSpec `yaml:"spec"`
}

type argoAppSpec struct {
	Project     string          `yaml:"project"`
	Source      argoAppSource   `yaml:"source"`
	Destination argoAppDest     `yaml:"destination"`
	SyncPolicy  *argoSyncPolicy `yaml:"syncPolicy,omitempty"`
}

type argoAppSource struct {
	RepoURL        string `yaml:"repoURL"`
	TargetRevision string `yaml:"targetRevision,omitempty"`
	Path           string `yaml:"path"`
}

type argoAppDest struct {
	Server    string `yaml:"server,omitempty"`
	Name      string `yaml:"name,omitempty"`
	Namespace string `yaml:"namespace,omitempty"`
}

type argoSyncPolicy struct {
	Automated *argoAutomatedSync `yaml:"automated,omitempty"`
}

type argoAutomatedSync struct {
	Enabled  bool `yaml:"enabled,omitempty"`
	Prune    bool `yaml:"prune,omitempty"`
	SelfHeal bool `yaml:"selfHeal,omitempty"`
}

type argoAppSetDoc struct {
	APIVersion string         `yaml:"apiVersion"`
	Kind       string         `yaml:"kind"`
	Metadata   objectMeta     `yaml:"metadata"`
	Spec       argoAppSetSpec `yaml:"spec"`
}

type argoAppSetSpec struct {
	GoTemplate        bool                `yaml:"goTemplate,omitempty"`
	GoTemplateOptions []string            `yaml:"goTemplateOptions,omitempty"`
	Generators        []argoAppSetGen     `yaml:"generators"`
	Strategy          *argoAppSetStrategy `yaml:"strategy,omitempty"`
	Template          argoAppSetTemplate  `yaml:"template"`
}

type argoAppSetStrategy struct {
	Type        string           `yaml:"type"`
	RollingSync *argoRollingSync `yaml:"rollingSync,omitempty"`
}

type argoRollingSync struct {
	Steps []argoRollingStep `yaml:"steps"`
}

type argoRollingStep struct {
	MatchExpressions []argoMatchExpression `yaml:"matchExpressions"`
}

type argoMatchExpression struct {
	Key      string   `yaml:"key"`
	Operator string   `yaml:"operator"`
	Values   []string `yaml:"values"`
}

type argoAppSetGen struct {
	List *argoListGen `yaml:"list,omitempty"`
}

type argoListGen struct {
	Elements []map[string]any `yaml:"elements"`
}

type argoAppSetTemplate struct {
	Metadata objectMeta  `yaml:"metadata"`
	Spec     argoAppSpec `yaml:"spec"`
}

type fleetGitRepoDoc struct {
	APIVersion string           `yaml:"apiVersion"`
	Kind       string           `yaml:"kind"`
	Metadata   objectMeta       `yaml:"metadata"`
	Spec       fleetGitRepoSpec `yaml:"spec"`
}

type fleetGitRepoSpec struct {
	Repo            string               `yaml:"repo"`
	Branch          string               `yaml:"branch,omitempty"`
	Paths           []string             `yaml:"paths,omitempty"`
	PollingInterval string               `yaml:"pollingInterval,omitempty"`
	Targets         []fleetGitRepoTarget `yaml:"targets,omitempty"`
}

type fleetGitRepoTarget struct {
	Name            string            `yaml:"name,omitempty"`
	ClusterName     string            `yaml:"clusterName,omitempty"`
	ClusterSelector *fleetMatchLabels `yaml:"clusterSelector,omitempty"`
}

type fleetMatchLabels struct {
	MatchLabels map[string]string `yaml:"matchLabels,omitempty"`
}

// Scaffold generates a clean, schema-validated GitOps repository directory tree and .sextant.yaml blueprint.
func Scaffold(bp *Blueprint) (*ir.RenderResult, error) {
	if bp == nil {
		return nil, fmt.Errorf("blueprint is nil")
	}
	copyBP := *bp
	copyBP.Tiers = append([]TierSpec(nil), bp.Tiers...)
	copyBP.Environments = append([]EnvironmentSpec(nil), bp.Environments...)
	copyBP.ApplyDefaults()
	if err := copyBP.Validate(); err != nil {
		return nil, err
	}

	res := &ir.RenderResult{Format: copyBP.Format}
	var files []ir.GeneratedFile

	bpYAML, err := yamlutil.MarshalDocument(&copyBP)
	if err != nil {
		return nil, err
	}
	files = append(files, ir.GeneratedFile{
		Path:    BlueprintFileName,
		Content: bpYAML,
	})
	files = append(files, ir.GeneratedFile{
		Path:    "README.md",
		Content: buildRepoREADME(&copyBP),
	})

	switch copyBP.Format {
	case ir.FormatFlux:
		fluxFiles, err := scaffoldFlux(&copyBP)
		if err != nil {
			return nil, err
		}
		files = append(files, fluxFiles...)
	case ir.FormatArgo:
		argoFiles, err := scaffoldArgo(&copyBP, &res.Diagnostics)
		if err != nil {
			return nil, err
		}
		files = append(files, argoFiles...)
	case ir.FormatFleetBundle, ir.FormatFleetHelmOp:
		fleetFiles, err := scaffoldFleet(&copyBP)
		if err != nil {
			return nil, err
		}
		files = append(files, fleetFiles...)
	}

	res.Files = files
	return res, nil
}

func emptyKustomizationFile(relPath string) (ir.GeneratedFile, error) {
	content, err := yamlutil.BuildKustomizationYAML([]string{})
	if err != nil {
		return ir.GeneratedFile{}, err
	}
	return ir.GeneratedFile{
		Path:      relPath,
		Content:   content,
		SchemaKey: "kustomization_v1beta1",
	}, nil
}

func kustomizationFile(relPath string, resources []string) (ir.GeneratedFile, error) {
	if resources == nil {
		resources = []string{}
	}
	content, err := yamlutil.BuildKustomizationYAML(resources)
	if err != nil {
		return ir.GeneratedFile{}, err
	}
	return ir.GeneratedFile{
		Path:      relPath,
		Content:   content,
		SchemaKey: "kustomization_v1beta1",
	}, nil
}

// scaffoldFlux deliberately writes no clusters/<env>/kustomization.yaml: `flux bootstrap --path=clusters/<env>`
// adds clusters/<env>/flux-system/, and kustomize-controller only auto-includes it when no kustomization.yaml
// exists there. An explicit file that omits flux-system silently drops Flux self-management.
func scaffoldFlux(bp *Blueprint) ([]ir.GeneratedFile, error) {
	var files []ir.GeneratedFile
	controllerNS := bp.EffectiveControllerNamespace()
	gitSource := bp.FluxGitSourceName

	if bp.Topology == TopologySingleTiered {
		envName := "main"
		if len(bp.Environments) > 0 && bp.Environments[0].Name != "" {
			envName = bp.Environments[0].Name
		}
		for _, tier := range bp.Tiers {
			kf, err := emptyKustomizationFile(path.Join(tier.Name, "kustomization.yaml"))
			if err != nil {
				return nil, err
			}
			files = append(files, kf)

			fkFile, err := buildFluxTierKustomization(tier, controllerNS, gitSource, "./"+tier.Name, path.Join("clusters", envName, tier.Name+".yaml"))
			if err != nil {
				return nil, err
			}
			files = append(files, fkFile)
		}
		return files, nil
	}

	// environments and fleet-matrix topologies use <tier>/base + <tier>/overlays/<env> + clusters/<env>/<tier>.yaml
	for _, tier := range bp.Tiers {
		baseK, err := emptyKustomizationFile(path.Join(tier.Name, "base", "kustomization.yaml"))
		if err != nil {
			return nil, err
		}
		files = append(files, baseK)
	}

	for _, env := range bp.Environments {
		for _, tier := range bp.Tiers {
			ovK, err := kustomizationFile(path.Join(tier.Name, "overlays", env.Name, "kustomization.yaml"), []string{"../../base"})
			if err != nil {
				return nil, err
			}
			files = append(files, ovK)

			syncPath := "./" + path.Join(tier.Name, "overlays", env.Name)
			fkFile, err := buildFluxTierKustomization(tier, controllerNS, gitSource, syncPath, path.Join("clusters", env.Name, tier.Name+".yaml"))
			if err != nil {
				return nil, err
			}
			files = append(files, fkFile)
		}
	}

	return files, nil
}

func buildFluxTierKustomization(tier TierSpec, controllerNS, gitSource, syncPath, outPath string) (ir.GeneratedFile, error) {
	var deps []fluxKustDepends
	for _, d := range tier.DependsOn {
		deps = append(deps, fluxKustDepends{Name: d})
	}
	var waitPtr *bool
	if tier.Wait {
		w := true
		waitPtr = &w
	}
	doc := fluxKustDoc{
		APIVersion: "kustomize.toolkit.fluxcd.io/v1",
		Kind:       "Kustomization",
		Metadata: objectMeta{
			Name:      tier.Name,
			Namespace: controllerNS,
		},
		Spec: fluxKustSpec{
			Interval: "10m",
			Path:     syncPath,
			Prune:    true,
			Wait:     waitPtr,
			SourceRef: fluxKustSourceRef{
				Kind: "GitRepository",
				Name: gitSource,
			},
			DependsOn: deps,
		},
	}
	raw, err := yamlutil.MarshalDocument(doc)
	if err != nil {
		return ir.GeneratedFile{}, err
	}
	return ir.GeneratedFile{
		Path:      outPath,
		Content:   raw,
		SchemaKey: "flux_kustomization_v1",
	}, nil
}

// argoWorkloadNamespace is the destination namespace for tier Applications. Manifests that omit
// metadata.namespace land here, matching kubectl, instead of in the Argo CD controller namespace.
const argoWorkloadNamespace = "default"

func scaffoldArgo(bp *Blueprint, diags *ir.Diagnostics) ([]ir.GeneratedFile, error) {
	var files []ir.GeneratedFile
	controllerNS := bp.EffectiveControllerNamespace()
	project := bp.ArgoProject
	finalizers := []string{"resources-finalizer.argocd.argoproj.io"}
	autoSync := &argoSyncPolicy{
		Automated: &argoAutomatedSync{
			Enabled:  true,
			Prune:    true,
			SelfHeal: true,
		},
	}

	switch bp.Topology {
	case TopologySingleTiered:
		var appFiles []string
		for _, tier := range bp.Tiers {
			tk, err := emptyKustomizationFile(path.Join(tier.Name, "kustomization.yaml"))
			if err != nil {
				return nil, err
			}
			files = append(files, tk)

			appName := bp.Name + "-" + tier.Name
			appFileName := tier.Name + "-app.yaml"
			doc := argoAppDoc{
				APIVersion: "argoproj.io/v1alpha1",
				Kind:       "Application",
				Metadata: objectMeta{
					Name:      appName,
					Namespace: controllerNS,
					Annotations: map[string]string{
						"argocd.argoproj.io/sync-wave": strconv.Itoa(tier.Order),
					},
					Finalizers: finalizers,
				},
				Spec: argoAppSpec{
					Project: project,
					Source: argoAppSource{
						RepoURL:        bp.GitRepoURL,
						TargetRevision: bp.GitBranch,
						Path:           tier.Name,
					},
					Destination: argoAppDest{
						Server:    "https://kubernetes.default.svc",
						Namespace: argoWorkloadNamespace,
					},
					SyncPolicy: autoSync,
				},
			}
			raw, err := yamlutil.MarshalDocument(doc)
			if err != nil {
				return nil, err
			}
			files = append(files, ir.GeneratedFile{
				Path:      path.Join("bootstrap", appFileName),
				Content:   raw,
				SchemaKey: "argo_application_v1alpha1",
			})
			appFiles = append(appFiles, appFileName)
		}

		rootRaw, err := buildArgoRootApp(bp, bp.Name+"-root", "bootstrap")
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:      path.Join("bootstrap", "root-app.yaml"),
			Content:   rootRaw,
			SchemaKey: "argo_application_v1alpha1",
		})
		bk, err := kustomizationFile(path.Join("bootstrap", "kustomization.yaml"), appFiles)
		if err != nil {
			return nil, err
		}
		files = append(files, bk)
		healthFiles, err := argoAppHealthPatch(diags)
		if err != nil {
			return nil, err
		}
		files = append(files, healthFiles...)

	case TopologyEnvironments:
		for _, tier := range bp.Tiers {
			bk, err := emptyKustomizationFile(path.Join(tier.Name, "base", "kustomization.yaml"))
			if err != nil {
				return nil, err
			}
			files = append(files, bk)
		}
		for _, env := range bp.Environments {
			var envAppFiles []string
			for _, tier := range bp.Tiers {
				ovK, err := kustomizationFile(path.Join(tier.Name, "overlays", env.Name, "kustomization.yaml"), []string{"../../base"})
				if err != nil {
					return nil, err
				}
				files = append(files, ovK)

				appFileName := tier.Name + "-app.yaml"
				dest := argoAppDest{
					Server:    "https://kubernetes.default.svc",
					Namespace: argoWorkloadNamespace,
				}
				if env.Cluster != "" {
					dest = argoAppDest{
						Name:      env.Cluster,
						Namespace: argoWorkloadNamespace,
					}
				}
				doc := argoAppDoc{
					APIVersion: "argoproj.io/v1alpha1",
					Kind:       "Application",
					Metadata: objectMeta{
						Name:      env.Name + "-" + tier.Name,
						Namespace: controllerNS,
						Annotations: map[string]string{
							"argocd.argoproj.io/sync-wave": strconv.Itoa(tier.Order),
						},
						Finalizers: finalizers,
					},
					Spec: argoAppSpec{
						Project: project,
						Source: argoAppSource{
							RepoURL:        bp.GitRepoURL,
							TargetRevision: bp.GitBranch,
							Path:           path.Join(tier.Name, "overlays", env.Name),
						},
						Destination: dest,
						SyncPolicy:  autoSync,
					},
				}
				raw, err := yamlutil.MarshalDocument(doc)
				if err != nil {
					return nil, err
				}
				files = append(files, ir.GeneratedFile{
					Path:      path.Join("bootstrap", env.Name, appFileName),
					Content:   raw,
					SchemaKey: "argo_application_v1alpha1",
				})
				envAppFiles = append(envAppFiles, appFileName)
			}
			ek, err := kustomizationFile(path.Join("bootstrap", env.Name, "kustomization.yaml"), envAppFiles)
			if err != nil {
				return nil, err
			}
			files = append(files, ek)

			// Sync waves only order resources inside one parent sync, so each environment gets its own
			// app-of-apps. bootstrap/<env>/kustomization.yaml does not list root-app.yaml, so it never manages itself.
			rootRaw, err := buildArgoRootApp(bp, bp.Name+"-"+env.Name+"-root", path.Join("bootstrap", env.Name))
			if err != nil {
				return nil, err
			}
			files = append(files, ir.GeneratedFile{
				Path:      path.Join("bootstrap", env.Name, "root-app.yaml"),
				Content:   rootRaw,
				SchemaKey: "argo_application_v1alpha1",
			})
		}
		healthFiles, err := argoAppHealthPatch(diags)
		if err != nil {
			return nil, err
		}
		files = append(files, healthFiles...)

	case TopologyFleetMatrix:
		if bp.ArgoMatrixStrategy != ArgoMatrixPerTier {
			matrixFiles, err := scaffoldArgoRollingMatrix(bp, diags)
			if err != nil {
				return nil, err
			}
			files = append(files, matrixFiles...)
			break
		}
		diags.Add(ir.SeverityWarning, "ARGO_PER_TIER_ORDER_UNENFORCED", "argoMatrixStrategy",
			"ApplicationSets ignore sync waves, so per-tier ApplicationSets do not enforce tier order.",
			"Use argoMatrixStrategy: rolling-sync (Progressive Syncs) to sequence tiers.")
		elements := make([]map[string]any, 0, len(bp.Environments))
		for _, env := range bp.Environments {
			cluster := env.Cluster
			if cluster == "" {
				cluster = env.Name
			}
			elements = append(elements, map[string]any{
				"name":      env.Name,
				"cluster":   cluster,
				"namespace": argoWorkloadNamespace,
			})
		}
		var setFiles []string
		for _, tier := range bp.Tiers {
			bk, err := emptyKustomizationFile(path.Join(tier.Name, "base", "kustomization.yaml"))
			if err != nil {
				return nil, err
			}
			files = append(files, bk)
			for _, env := range bp.Environments {
				ovK, err := kustomizationFile(path.Join(tier.Name, "overlays", env.Name, "kustomization.yaml"), []string{"../../base"})
				if err != nil {
					return nil, err
				}
				files = append(files, ovK)
			}

			setFileName := tier.Name + "-applicationset.yaml"
			setDoc := argoAppSetDoc{
				APIVersion: "argoproj.io/v1alpha1",
				Kind:       "ApplicationSet",
				Metadata: objectMeta{
					Name:      bp.Name + "-" + tier.Name,
					Namespace: controllerNS,
				},
				Spec: argoAppSetSpec{
					Generators: []argoAppSetGen{{
						List: &argoListGen{Elements: elements},
					}},
					Template: argoAppSetTemplate{
						Metadata: objectMeta{
							Name:      "{{name}}-" + tier.Name,
							Namespace: controllerNS,
							Annotations: map[string]string{
								"argocd.argoproj.io/sync-wave": strconv.Itoa(tier.Order),
							},
							Finalizers: finalizers,
						},
						Spec: argoAppSpec{
							Project: project,
							Source: argoAppSource{
								RepoURL:        bp.GitRepoURL,
								TargetRevision: bp.GitBranch,
								Path:           tier.Name + "/overlays/{{name}}",
							},
							Destination: argoAppDest{
								Name:      "{{cluster}}",
								Namespace: "{{namespace}}",
							},
							SyncPolicy: autoSync,
						},
					},
				},
			}
			raw, err := yamlutil.MarshalDocument(setDoc)
			if err != nil {
				return nil, err
			}
			files = append(files, ir.GeneratedFile{
				Path:      path.Join("bootstrap", setFileName),
				Content:   raw,
				SchemaKey: "argo_applicationset_v1alpha1",
			})
			setFiles = append(setFiles, setFileName)
		}
		bk, err := kustomizationFile(path.Join("bootstrap", "kustomization.yaml"), setFiles)
		if err != nil {
			return nil, err
		}
		files = append(files, bk)
	}

	return files, nil
}

// fleetLocalNamespace is the Fleet workspace whose GitRepos deploy to the management (local) cluster.
const fleetLocalNamespace = "fleet-local"

// fleetTierMarkersDir holds one always-Ready marker bundle per tier. Fleet blocks a bundle whose dependsOn
// selector matches no BundleDeployment on its cluster, so each tier needs at least one labelled bundle on every
// targeted cluster even before (or without) real workloads in that tier.
const fleetTierMarkersDir = "fleet-tiers"

func scaffoldFleet(bp *Blueprint) ([]ir.GeneratedFile, error) {
	var files []ir.GeneratedFile
	controllerNS := bp.EffectiveControllerNamespace()
	var gitRepoFiles []string

	// Multi-environment topologies scope downstream GitRepos to the blueprint's environments; bundles then
	// customize (or exclude) per environment. single-tiered keeps Fleet's default targeting.
	var envTargets []fleetGitRepoTarget
	if bp.Topology != TopologySingleTiered {
		for _, env := range bp.Environments {
			et := envTarget(env)
			gt := fleetGitRepoTarget{Name: et.Name, ClusterName: et.ClusterName}
			if len(et.ClusterSelector) > 0 {
				gt.ClusterSelector = &fleetMatchLabels{MatchLabels: et.ClusterSelector}
			}
			envTargets = append(envTargets, gt)
		}
	}

	addGitRepo := func(name, namespace string, paths []string, targets []fleetGitRepoTarget) error {
		raw, err := yamlutil.MarshalDocument(fleetGitRepoDoc{
			APIVersion: "fleet.cattle.io/v1alpha1",
			Kind:       "GitRepo",
			Metadata:   objectMeta{Name: name, Namespace: namespace},
			Spec: fleetGitRepoSpec{
				Repo:            bp.GitRepoURL,
				Branch:          bp.GitBranch,
				Paths:           paths,
				PollingInterval: "10m",
				Targets:         targets,
			},
		})
		if err != nil {
			return err
		}
		fileName := name + "-gitrepo.yaml"
		files = append(files, ir.GeneratedFile{
			Path:      path.Join("clusters", "fleet-gitrepos", fileName),
			Content:   raw,
			SchemaKey: "fleet_gitrepo_v1alpha1",
		})
		gitRepoFiles = append(gitRepoFiles, fileName)
		return nil
	}

	for _, tier := range bp.Tiers {
		fileName := tier.Name + "-gitrepo.yaml"
		if bp.Format == ir.FormatFleetHelmOp {
			// HelmOp objects are reconciled by the Fleet controller on the management cluster, so the tier
			// GitRepo delivers them to fleet-local; each HelmOp's own spec.targets picks downstream clusters.
			if err := addGitRepo(tier.Name, fleetLocalNamespace, []string{tier.Name}, nil); err != nil {
				return nil, err
			}
			tk, err := emptyKustomizationFile(path.Join(tier.Name, "kustomization.yaml"))
			if err != nil {
				return nil, err
			}
			files = append(files, tk)
		} else {
			if err := addGitRepo(tier.Name, controllerNS, []string{tier.Name}, envTargets); err != nil {
				return nil, err
			}
			files = append(files, ir.GeneratedFile{
				Path:    path.Join(tier.Name, "README.md"),
				Content: fmt.Sprintf("# %s tier\n\nPlace Rancher Fleet `fleet.yaml` bundle directories inside `%s/<app>/`.\nManaged by `clusters/fleet-gitrepos/%s`.\n\nBundles placed with `sextant generate --tier %s` carry the label `%s: %s` and `dependsOn` selectors for earlier tiers, so Fleet deploys them in tier order.\n", tier.Name, tier.Name, fileName, tier.Name, TierLabel, tier.Name),
			})
		}

		marker, err := fleetTierMarker(tier)
		if err != nil {
			return nil, err
		}
		files = append(files, marker...)
	}
	if err := addGitRepo("sextant-tiers", controllerNS, []string{fleetTierMarkersDir}, envTargets); err != nil {
		return nil, err
	}

	gk, err := kustomizationFile(path.Join("clusters", "fleet-gitrepos", "kustomization.yaml"), gitRepoFiles)
	if err != nil {
		return nil, err
	}
	files = append(files, gk)
	return files, nil
}

// fleetTierMarker builds fleet-tiers/<tier>/: a bundle labelled with the tier that deploys a single ConfigMap.
func fleetTierMarker(tier TierSpec) ([]ir.GeneratedFile, error) {
	dir := path.Join(fleetTierMarkersDir, tier.Name)
	fleetYAML, err := yamlutil.MarshalDocument(map[string]any{
		"labels":           map[string]string{TierLabel: tier.Name},
		"defaultNamespace": "default",
	})
	if err != nil {
		return nil, err
	}
	cm, err := yamlutil.MarshalDocument(map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name":   "sextant-tier-" + tier.Name,
			"labels": map[string]string{TierLabel: tier.Name},
		},
		"data": map[string]string{"tier": tier.Name, "order": strconv.Itoa(tier.Order)},
	})
	if err != nil {
		return nil, err
	}
	return []ir.GeneratedFile{
		{Path: path.Join(dir, "fleet.yaml"), Content: fleetYAML, SchemaKey: "fleet_fleetyaml"},
		{Path: path.Join(dir, "tier-marker.yaml"), Content: cm},
	}, nil
}

func buildRepoREADME(bp *Blueprint) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", bp.Name)
	fmt.Fprintf(&b, "GitOps repository layout managed by **Sextant** (`.sextant.yaml`).\n\n")
	fmt.Fprintf(&b, "- **Format:** `%s`\n", bp.Format)
	fmt.Fprintf(&b, "- **Topology:** `%s`\n", bp.Topology)
	fmt.Fprintf(&b, "- **Git Repo:** `%s` (`%s`)\n\n", bp.GitRepoURL, bp.GitBranch)
	b.WriteString("## Reconciliation Tiers\n\n")
	for _, t := range bp.Tiers {
		deps := "none"
		if len(t.DependsOn) > 0 {
			deps = strings.Join(t.DependsOn, ", ")
		}
		fmt.Fprintf(&b, "%d. **%s** (dependsOn: `%s`, wait: `%v`)\n", t.Order+1, t.Name, deps, t.Wait)
	}
	if len(bp.Environments) > 0 {
		b.WriteString("\n## Environments / Clusters\n\n")
		for _, env := range bp.Environments {
			fmt.Fprintf(&b, "- `%s`\n", env.Name)
		}
	}
	b.WriteString("\n## Tier Ordering\n\n")
	b.WriteString(tierOrderingNotes(bp))
	b.WriteString("\n## Common Commands\n\n")
	b.WriteString("```bash\n")
	b.WriteString("sextant arch tree .\n")
	b.WriteString("sextant arch lint .\n")
	fmt.Fprintf(&b, "sextant generate --to %s --chart oci://ghcr.io/stefanprodan/charts/podinfo --tier %s -o .\n", bp.Format, bp.Tiers[len(bp.Tiers)-1].Name)
	b.WriteString("```\n")
	return b.String()
}

func buildArgoRootApp(bp *Blueprint, name, syncPath string) (string, error) {
	controllerNS := bp.EffectiveControllerNamespace()
	return yamlutil.MarshalDocument(argoAppDoc{
		APIVersion: "argoproj.io/v1alpha1",
		Kind:       "Application",
		Metadata: objectMeta{
			Name:       name,
			Namespace:  controllerNS,
			Finalizers: []string{"resources-finalizer.argocd.argoproj.io"},
		},
		Spec: argoAppSpec{
			Project: bp.ArgoProject,
			Source: argoAppSource{
				RepoURL:        bp.GitRepoURL,
				TargetRevision: bp.GitBranch,
				Path:           syncPath,
			},
			// Tier Application CRs live in the Argo CD namespace on the control-plane cluster.
			Destination: argoAppDest{
				Server:    "https://kubernetes.default.svc",
				Namespace: controllerNS,
			},
			SyncPolicy: &argoSyncPolicy{Automated: &argoAutomatedSync{Enabled: true, Prune: true, SelfHeal: true}},
		},
	})
}

// argoApplicationHealthLua is the upstream Argo CD snippet that restores Application health assessment
// (removed in Argo CD 1.8). Without it, sync waves between child Applications do not wait for health.
const argoApplicationHealthLua = `hs = {}
hs.status = "Progressing"
hs.message = ""
if obj.status ~= nil then
  if obj.status.health ~= nil then
    hs.status = obj.status.health.status
    if obj.status.health.message ~= nil then
      hs.message = obj.status.health.message
    end
  end
end
return hs
`

// argoAppHealthPatch emits an opt-in argocd-cm patch. It is deliberately not listed in any kustomization:
// argocd-cm holds cluster-wide settings, and applying a full ConfigMap would overwrite them.
func argoAppHealthPatch(diags *ir.Diagnostics) ([]ir.GeneratedFile, error) {
	raw, err := yamlutil.MarshalDocument(map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": "argocd-cm"},
		"data":       map[string]string{"resource.customizations.health.argoproj.io_Application": argoApplicationHealthLua},
	})
	if err != nil {
		return nil, err
	}
	diags.Add(ir.SeverityInfo, "ARGO_APPLICATION_HEALTH_REQUIRED", "bootstrap/"+argoHealthPatchFile,
		"Tier Applications are ordered with sync waves, which only wait for health when argocd-cm restores Application health checks.",
		"kubectl -n argocd patch configmap argocd-cm --patch-file bootstrap/"+argoHealthPatchFile)
	return []ir.GeneratedFile{{Path: path.Join("bootstrap", argoHealthPatchFile), Content: raw}}, nil
}

const (
	argoHealthPatchFile           = "argocd-cm-application-health.patch.yaml"
	argoProgressiveSyncsPatchFile = "argocd-cmd-params-progressive-syncs.patch.yaml"
)

// scaffoldArgoRollingMatrix builds one goTemplate ApplicationSet over environment x tier whose RollingSync steps
// release tiers in Order. Tiers sharing an Order share a step. RollingSync disables autosync on generated apps
// and the ApplicationSet controller syncs each step once the previous one is Healthy.
func scaffoldArgoRollingMatrix(bp *Blueprint, diags *ir.Diagnostics) ([]ir.GeneratedFile, error) {
	var files []ir.GeneratedFile
	controllerNS := bp.EffectiveControllerNamespace()

	var elements []map[string]any
	for _, tier := range bp.Tiers {
		bk, err := emptyKustomizationFile(path.Join(tier.Name, "base", "kustomization.yaml"))
		if err != nil {
			return nil, err
		}
		files = append(files, bk)
		for _, env := range bp.Environments {
			ovK, err := kustomizationFile(path.Join(tier.Name, "overlays", env.Name, "kustomization.yaml"), []string{"../../base"})
			if err != nil {
				return nil, err
			}
			files = append(files, ovK)
			cluster := env.Cluster
			if cluster == "" {
				cluster = env.Name
			}
			elements = append(elements, map[string]any{"env": env.Name, "cluster": cluster, "tier": tier.Name})
		}
	}

	var steps []argoRollingStep
	for i := 0; i < len(bp.Tiers); {
		j := i
		var names []string
		for j < len(bp.Tiers) && bp.Tiers[j].Order == bp.Tiers[i].Order {
			names = append(names, bp.Tiers[j].Name)
			j++
		}
		steps = append(steps, argoRollingStep{MatchExpressions: []argoMatchExpression{{Key: TierLabel, Operator: "In", Values: names}}})
		i = j
	}

	setDoc := argoAppSetDoc{
		APIVersion: "argoproj.io/v1alpha1",
		Kind:       "ApplicationSet",
		Metadata:   objectMeta{Name: bp.Name + "-tiers", Namespace: controllerNS},
		Spec: argoAppSetSpec{
			GoTemplate:        true,
			GoTemplateOptions: []string{"missingkey=error"},
			Generators:        []argoAppSetGen{{List: &argoListGen{Elements: elements}}},
			Strategy:          &argoAppSetStrategy{Type: "RollingSync", RollingSync: &argoRollingSync{Steps: steps}},
			Template: argoAppSetTemplate{
				Metadata: objectMeta{
					Name:       "{{.env}}-{{.tier}}",
					Namespace:  controllerNS,
					Labels:     map[string]string{TierLabel: "{{.tier}}", "sextant.io/env": "{{.env}}"},
					Finalizers: []string{"resources-finalizer.argocd.argoproj.io"},
				},
				Spec: argoAppSpec{
					Project: bp.ArgoProject,
					Source: argoAppSource{
						RepoURL:        bp.GitRepoURL,
						TargetRevision: bp.GitBranch,
						Path:           "{{.tier}}/overlays/{{.env}}",
					},
					Destination: argoAppDest{Name: "{{.cluster}}", Namespace: argoWorkloadNamespace},
				},
			},
		},
	}
	raw, err := yamlutil.MarshalDocument(setDoc)
	if err != nil {
		return nil, err
	}
	setFile := bp.Name + "-tiers-applicationset.yaml"
	files = append(files, ir.GeneratedFile{
		Path:      path.Join("bootstrap", setFile),
		Content:   raw,
		SchemaKey: "argo_applicationset_v1alpha1",
	})
	bk, err := kustomizationFile(path.Join("bootstrap", "kustomization.yaml"), []string{setFile})
	if err != nil {
		return nil, err
	}
	files = append(files, bk)

	patch, err := yamlutil.MarshalDocument(map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": "argocd-cmd-params-cm"},
		"data":       map[string]string{"applicationsetcontroller.enable.progressive.syncs": "true"},
	})
	if err != nil {
		return nil, err
	}
	files = append(files, ir.GeneratedFile{Path: path.Join("bootstrap", argoProgressiveSyncsPatchFile), Content: patch})
	diags.Add(ir.SeverityInfo, "ARGO_PROGRESSIVE_SYNCS_REQUIRED", "bootstrap/"+argoProgressiveSyncsPatchFile,
		"Tier order uses ApplicationSet Progressive Syncs (RollingSync), which must be enabled on the ApplicationSet controller. Generated Applications have autosync disabled; the controller syncs each tier step in order.",
		"kubectl -n argocd patch configmap argocd-cmd-params-cm --patch-file bootstrap/"+argoProgressiveSyncsPatchFile+" && kubectl -n argocd rollout restart deployment argocd-applicationset-controller")
	return files, nil
}

// tierOrderingNotes explains, per engine, what enforces tier order and what the operator must enable.
func tierOrderingNotes(bp *Blueprint) string {
	switch bp.Format {
	case ir.FormatFlux:
		return "Each tier is a Flux `Kustomization` in `clusters/<env>/<tier>.yaml` with `spec.dependsOn` on earlier tiers.\n" +
			"Run `flux bootstrap ... --path=clusters/<env>`; do not add a `kustomization.yaml` to `clusters/<env>/` " +
			"unless it lists `flux-system`.\n"
	case ir.FormatArgo:
		if bp.Topology == TopologyFleetMatrix && bp.ArgoMatrixStrategy != ArgoMatrixPerTier {
			return "One ApplicationSet generates an Application per environment and tier, labelled `" + TierLabel + "`.\n" +
				"Its `RollingSync` strategy syncs one tier at a time and waits for Healthy before the next.\n" +
				"Enable Progressive Syncs first: `kubectl -n argocd patch configmap argocd-cmd-params-cm --patch-file bootstrap/" + argoProgressiveSyncsPatchFile + "` " +
				"and restart `argocd-applicationset-controller`. Generated Applications have autosync disabled by design.\n"
		}
		if bp.Topology == TopologyFleetMatrix {
			return "`argoMatrixStrategy: per-tier`: one ApplicationSet per tier. ApplicationSets ignore sync waves, so tier order is **not** enforced.\n"
		}
		return "Tier Applications carry `argocd.argoproj.io/sync-wave` and are synced by a root app-of-apps (`root-app.yaml`).\n" +
			"Waves only wait for child Application health once argocd-cm restores it: " +
			"`kubectl -n argocd patch configmap argocd-cm --patch-file bootstrap/" + argoHealthPatchFile + "`.\n" +
			"Apply the root app once with `kubectl apply -f bootstrap/.../root-app.yaml`.\n"
	default:
		return "Bundles placed with `sextant generate --tier` carry the label `" + TierLabel + ": <tier>` and `dependsOn` selectors on earlier tiers.\n" +
			"`" + fleetTierMarkersDir + "/<tier>/` holds an always-Ready marker bundle per tier (delivered by the `sextant-tiers` GitRepo), " +
			"because Fleet blocks a bundle whose dependsOn selector matches nothing on its cluster.\n"
	}
}
