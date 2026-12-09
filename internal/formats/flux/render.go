package flux

import (
	"fmt"
	"path"
	"strings"

	"sextant/internal/formats/yamlutil"
	"sextant/internal/ir"
)

const defaultNamespace = "flux-system"

// Adapter renders canonical DeploymentSpecs into Flux v2 GitOps manifests.
type Adapter struct{}

// New returns a Flux v2 format adapter.
func New() *Adapter {
	return &Adapter{}
}

func (a *Adapter) Format() ir.Format { return ir.FormatFlux }

func (a *Adapter) DisplayName() string { return "Flux v2" }

func (a *Adapter) Description() string {
	return "Flux v2 HelmRelease (v2) with HelmRepository, OCIRepository, or GitRepository (v1)"
}

type objectMeta struct {
	Name        string            `yaml:"name"`
	Namespace   string            `yaml:"namespace,omitempty"`
	Labels      map[string]string `yaml:"labels,omitempty"`
	Annotations map[string]string `yaml:"annotations,omitempty"`
}

type localObjectRef struct {
	Name string `yaml:"name"`
}

type helmRepositoryDoc struct {
	APIVersion string             `yaml:"apiVersion"`
	Kind       string             `yaml:"kind"`
	Metadata   objectMeta         `yaml:"metadata"`
	Spec       helmRepositorySpec `yaml:"spec"`
}

type helmRepositorySpec struct {
	Interval  string          `yaml:"interval"`
	Type      string          `yaml:"type,omitempty"`
	URL       string          `yaml:"url"`
	SecretRef *localObjectRef `yaml:"secretRef,omitempty"`
	Insecure  bool            `yaml:"insecure,omitempty"`
}

type ociRepositoryDoc struct {
	APIVersion string            `yaml:"apiVersion"`
	Kind       string            `yaml:"kind"`
	Metadata   objectMeta        `yaml:"metadata"`
	Spec       ociRepositorySpec `yaml:"spec"`
}

type ociRepositorySpec struct {
	Interval  string          `yaml:"interval"`
	URL       string          `yaml:"url"`
	Ref       *ociRef         `yaml:"ref,omitempty"`
	SecretRef *localObjectRef `yaml:"secretRef,omitempty"`
	Insecure  bool            `yaml:"insecure,omitempty"`
}

type ociRef struct {
	Digest string `yaml:"digest,omitempty"`
	Semver string `yaml:"semver,omitempty"`
	Tag    string `yaml:"tag,omitempty"`
}

type gitRepositoryDoc struct {
	APIVersion string            `yaml:"apiVersion"`
	Kind       string            `yaml:"kind"`
	Metadata   objectMeta        `yaml:"metadata"`
	Spec       gitRepositorySpec `yaml:"spec"`
}

type gitRepositorySpec struct {
	Interval  string          `yaml:"interval"`
	URL       string          `yaml:"url"`
	Ref       *gitRef         `yaml:"ref,omitempty"`
	SecretRef *localObjectRef `yaml:"secretRef,omitempty"`
}

type gitRef struct {
	Branch string `yaml:"branch,omitempty"`
	Tag    string `yaml:"tag,omitempty"`
}

type helmReleaseDoc struct {
	APIVersion string          `yaml:"apiVersion"`
	Kind       string          `yaml:"kind"`
	Metadata   objectMeta      `yaml:"metadata"`
	Spec       helmReleaseSpec `yaml:"spec"`
}

type helmReleaseSpec struct {
	Interval        string               `yaml:"interval"`
	Timeout         string               `yaml:"timeout,omitempty"`
	Suspend         bool                 `yaml:"suspend,omitempty"`
	ReleaseName     string               `yaml:"releaseName,omitempty"`
	TargetNamespace string               `yaml:"targetNamespace,omitempty"`
	Chart           *helmChartTemplate   `yaml:"chart,omitempty"`
	ChartRef        *chartRef            `yaml:"chartRef,omitempty"`
	Install         *installSpec         `yaml:"install,omitempty"`
	Upgrade         *upgradeSpec         `yaml:"upgrade,omitempty"`
	DriftDetection  *driftDetectionSpec  `yaml:"driftDetection,omitempty"`
	DependsOn       []dependsOnRef       `yaml:"dependsOn,omitempty"`
	Values          map[string]any       `yaml:"values,omitempty"`
	ValuesFrom      []valuesReference    `yaml:"valuesFrom,omitempty"`
}

type helmChartTemplate struct {
	Spec helmChartSpec `yaml:"spec"`
}

type helmChartSpec struct {
	Chart       string        `yaml:"chart"`
	Version     string        `yaml:"version,omitempty"`
	SourceRef   sourceRefSpec `yaml:"sourceRef"`
	Interval    string        `yaml:"interval,omitempty"`
	ValuesFiles []string      `yaml:"valuesFiles,omitempty"`
}

type sourceRefSpec struct {
	Kind      string `yaml:"kind"`
	Name      string `yaml:"name"`
	Namespace string `yaml:"namespace,omitempty"`
}

type chartRef struct {
	Kind      string `yaml:"kind"`
	Name      string `yaml:"name"`
	Namespace string `yaml:"namespace,omitempty"`
}

type installSpec struct {
	CreateNamespace         bool                `yaml:"createNamespace,omitempty"`
	CRDs                    string              `yaml:"crds,omitempty"`
	DisableHooks            bool                `yaml:"disableHooks,omitempty"`
	DisableWait             bool                `yaml:"disableWait,omitempty"`
	DisableSchemaValidation bool                `yaml:"disableSchemaValidation,omitempty"`
	ServerSideApply         *bool               `yaml:"serverSideApply,omitempty"`
	Remediation             *installRemediation `yaml:"remediation,omitempty"`
}

type installRemediation struct {
	Retries int `yaml:"retries,omitempty"`
}

type upgradeSpec struct {
	CRDs                    string              `yaml:"crds,omitempty"`
	Force                   bool                `yaml:"force,omitempty"`
	CleanupOnFail           bool                `yaml:"cleanupOnFail,omitempty"`
	DisableHooks            bool                `yaml:"disableHooks,omitempty"`
	DisableWait             bool                `yaml:"disableWait,omitempty"`
	DisableSchemaValidation bool                `yaml:"disableSchemaValidation,omitempty"`
	ServerSideApply         string              `yaml:"serverSideApply,omitempty"`
	Remediation             *upgradeRemediation `yaml:"remediation,omitempty"`
}

type upgradeRemediation struct {
	Retries int `yaml:"retries,omitempty"`
}

type driftDetectionSpec struct {
	Mode   string            `yaml:"mode,omitempty"`
	Ignore []driftIgnoreRule `yaml:"ignore,omitempty"`
}

type driftIgnoreRule struct {
	Paths  []string          `yaml:"paths"`
	Target *driftIgnoreTarget `yaml:"target,omitempty"`
}

type driftIgnoreTarget struct {
	Group     string `yaml:"group,omitempty"`
	Version   string `yaml:"version,omitempty"`
	Kind      string `yaml:"kind,omitempty"`
	Name      string `yaml:"name,omitempty"`
	Namespace string `yaml:"namespace,omitempty"`
}

type dependsOnRef struct {
	Name      string `yaml:"name"`
	Namespace string `yaml:"namespace,omitempty"`
}

type valuesReference struct {
	Kind       string `yaml:"kind"`
	Name       string `yaml:"name"`
	ValuesKey  string `yaml:"valuesKey,omitempty"`
	TargetPath string `yaml:"targetPath,omitempty"`
	Optional   bool   `yaml:"optional,omitempty"`
}

// Render generates Flux v2 manifests (source resource + HelmRelease + optional namespace/kustomization).
func (a *Adapter) Render(spec *ir.DeploymentSpec, opts ir.RenderOptions) (*ir.RenderResult, error) {
	res := &ir.RenderResult{Format: ir.FormatFlux}
	if err := spec.Validate(); err != nil {
		res.Diagnostics.Add(ir.SeverityError, "INVALID_SPEC", "", err.Error(), "")
		return res, err
	}
	if spec.Source.Kind == ir.SourceLocal {
		msg := fmt.Sprintf("Flux cannot pull a local chart path (%q) without a remote source", spec.Source.LocalPath)
		res.Diagnostics.Add(ir.SeverityError, "LOCAL_SOURCE_UNSUPPORTED", "source.localPath", msg, "Provide a Helm repo URL, OCI registry URL, or Git repository URL")
		return res, fmt.Errorf("%s", msg)
	}
	if spec.EffectiveWorkloadKind() != ir.WorkloadHelm {
		return a.renderNonHelm(spec, opts, res)
	}

	name := ir.ToDNS1123(spec.Name)
	controllerNS := spec.ControllerNamespace
	if controllerNS == "" {
		controllerNS = defaultNamespace
	}
	interval := spec.Sync.Interval
	if interval == "" {
		interval = "10m"
	}

	var files []ir.GeneratedFile
	var resourcePaths []string

	if opts.IncludeNamespace && spec.TargetNamespace != "" {
		nsYAML, err := yamlutil.BuildNamespaceYAML(spec.TargetNamespace)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:    "namespace.yaml",
			Content: nsYAML,
		})
		resourcePaths = append(resourcePaths, "namespace.yaml")
	}

	var secretRef *localObjectRef
	if spec.Source.AuthSecretRef != "" {
		secretRef = &localObjectRef{Name: spec.Source.AuthSecretRef}
		res.Diagnostics.Add(ir.SeverityInfo, "AUTH_SECRET_REF", "source.authSecretRef",
			fmt.Sprintf("Referenced credentials Secret %q in namespace %q.", spec.Source.AuthSecretRef, controllerNS),
			"Ensure the Secret exists with registry/repo credentials before reconciling.")
	}

	sourceName := name
	var hrChart *helmChartTemplate
	var hrChartRef *chartRef

	switch spec.Source.Kind {
	case ir.SourceHelmRepo:
		repoDoc := helmRepositoryDoc{
			APIVersion: "source.toolkit.fluxcd.io/v1",
			Kind:       "HelmRepository",
			Metadata: objectMeta{
				Name:      sourceName,
				Namespace: controllerNS,
			},
			Spec: helmRepositorySpec{
				Interval:  interval,
				URL:       spec.Source.RepoURL,
				SecretRef: secretRef,
				Insecure:  spec.Source.InsecureSkipTLS,
			},
		}
		content, err := yamlutil.MarshalDocument(repoDoc)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:      "helmrepository.yaml",
			Content:   content,
			SchemaKey: "flux_helmrepository_v1",
		})
		resourcePaths = append(resourcePaths, "helmrepository.yaml")

		hrChart = &helmChartTemplate{
			Spec: helmChartSpec{
				Chart:   spec.Source.Chart,
				Version: spec.Source.Version,
				SourceRef: sourceRefSpec{
					Kind: "HelmRepository",
					Name: sourceName,
				},
				Interval:    interval,
				ValuesFiles: spec.ValuesFiles,
			},
		}

	case ir.SourceOCI:
		if opts.FluxUseLegacyHelmRepo {
			repoDoc := helmRepositoryDoc{
				APIVersion: "source.toolkit.fluxcd.io/v1",
				Kind:       "HelmRepository",
				Metadata: objectMeta{
					Name:      sourceName,
					Namespace: controllerNS,
				},
				Spec: helmRepositorySpec{
					Interval:  interval,
					Type:      "oci",
					URL:       spec.Source.FluxHelmOCIRepoURL(),
					SecretRef: secretRef,
					Insecure:  spec.Source.InsecureSkipTLS,
				},
			}
			content, err := yamlutil.MarshalDocument(repoDoc)
			if err != nil {
				return nil, err
			}
			files = append(files, ir.GeneratedFile{
				Path:      "helmrepository.yaml",
				Content:   content,
				SchemaKey: "flux_helmrepository_v1",
			})
			resourcePaths = append(resourcePaths, "helmrepository.yaml")

			hrChart = &helmChartTemplate{
				Spec: helmChartSpec{
					Chart:   spec.Source.Chart,
					Version: spec.Source.Version,
					SourceRef: sourceRefSpec{
						Kind: "HelmRepository",
						Name: sourceName,
					},
					Interval:    interval,
					ValuesFiles: spec.ValuesFiles,
				},
			}
		} else {
			f, err := emitOCIRepository(spec, sourceName, controllerNS, interval, secretRef)
			if err != nil {
				return nil, err
			}
			files = append(files, f)
			resourcePaths = append(resourcePaths, f.Path)

			hrChartRef = &chartRef{
				Kind: "OCIRepository",
				Name: sourceName,
			}
			if len(spec.ValuesFiles) > 0 {
				res.Diagnostics.Add(ir.SeverityLossy, "FLUX_OCI_VALUES_FILES", "valuesFiles",
					"HelmRelease using OCIRepository chartRef does not reference external valuesFiles.",
					"Inline values in spec.values, use valuesFrom ConfigMaps/Secrets, or switch to legacy HelmRepository OCI mode.")
			}
		}

	case ir.SourceGit:
		f, err := emitGitRepository(spec, sourceName, controllerNS, interval, secretRef)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
		resourcePaths = append(resourcePaths, f.Path)

		hrChart = &helmChartTemplate{
			Spec: helmChartSpec{
				Chart: spec.Source.GitPath,
				SourceRef: sourceRefSpec{
					Kind: "GitRepository",
					Name: sourceName,
				},
				Interval:    interval,
				ValuesFiles: spec.ValuesFiles,
			},
		}
	}

	if spec.Source.Kind == ir.SourceHelmRepo && len(spec.ValuesFiles) > 0 {
		res.Diagnostics.Add(ir.SeverityLossy, "FLUX_HELMREPO_VALUES_FILES", "valuesFiles",
			"valuesFiles on HelmRepository sources only resolve files bundled inside the chart archive.",
			"For external Git values files, move values into spec.values or valuesFrom ConfigMaps/Secrets.")
	}

	values, err := spec.EffectiveValues()
	if err != nil {
		return nil, err
	}

	hrSpec := helmReleaseSpec{
		Interval:    interval,
		Timeout:     spec.Sync.Timeout,
		Suspend:     !spec.Sync.Automated,
		ReleaseName: spec.EffectiveReleaseName(),
		Chart:       hrChart,
		ChartRef:    hrChartRef,
		Values:      values,
	}
	if spec.TargetNamespace != "" && spec.TargetNamespace != controllerNS {
		hrSpec.TargetNamespace = spec.TargetNamespace
	}

	hrSpec.Install = buildInstallSpec(spec.Sync)
	hrSpec.Upgrade = buildUpgradeSpec(spec.Sync)
	if spec.Sync.Atomic {
		res.Diagnostics.Add(ir.SeverityInfo, "FLUX_ATOMIC_REMEDIATION", "sync.atomic",
			"Mapped atomic rollback behavior to upgrade.cleanupOnFail and remediation.", "")
	}

	if spec.Sync.SelfHeal || len(spec.IgnoreDifferences) > 0 {
		mode := "enabled"
		if !spec.Sync.SelfHeal {
			mode = "warn"
		}
		dd := &driftDetectionSpec{Mode: mode}
		for _, rule := range spec.IgnoreDifferences {
			if len(rule.JQPathExpressions) > 0 || len(rule.ManagedFieldsManagers) > 0 {
				res.Diagnostics.Add(ir.SeverityLossy, "FLUX_DRIFT_IGNORE_UNSUPPORTED_MATCHER", "ignoreDifferences",
					fmt.Sprintf("Flux HelmRelease driftDetection.ignore for %s only supports JSON Pointers (paths); jqPathExpressions/managedFieldsManagers cannot be translated directly.", rule.Kind),
					"Convert jqPathExpressions to explicit RFC 6901 JSON Pointer paths in spec.driftDetection.ignore[].paths.")
			}
			if len(rule.JSONPointers) == 0 {
				continue
			}
			var target *driftIgnoreTarget
			if rule.Kind != "" || rule.Name != "" || rule.Group != "" || rule.Version != "" || rule.Namespace != "" {
				target = &driftIgnoreTarget{
					Group:     rule.Group,
					Version:   rule.Version,
					Kind:      rule.Kind,
					Name:      rule.Name,
					Namespace: rule.Namespace,
				}
			}
			dd.Ignore = append(dd.Ignore, driftIgnoreRule{
				Paths:  rule.JSONPointers,
				Target: target,
			})
		}
		hrSpec.DriftDetection = dd
	}

	for _, dep := range spec.DependsOn {
		hrSpec.DependsOn = append(hrSpec.DependsOn, dependsOnRef{
			Name:      dep.Name,
			Namespace: dep.Namespace,
		})
	}

	for _, vf := range spec.ValuesFrom {
		if vf.Namespace != "" && vf.Namespace != controllerNS {
			res.Diagnostics.Add(ir.SeverityWarning, "FLUX_VALUES_FROM_CROSS_NAMESPACE", "valuesFrom",
				fmt.Sprintf("Flux HelmRelease valuesFrom %q (%s) must reside in namespace %q; omitted cross-namespace reference %q.",
					vf.Name, vf.Kind, controllerNS, vf.Namespace),
				"Replicate the ConfigMap/Secret into "+controllerNS+".")
		}
		hrSpec.ValuesFrom = append(hrSpec.ValuesFrom, valuesReference{
			Kind:       vf.Kind,
			Name:       vf.Name,
			ValuesKey:  vf.ValuesKey,
			TargetPath: vf.TargetPath,
			Optional:   vf.Optional,
		})
	}

	if len(spec.Targets) > 0 && !(len(spec.Targets) == 1 && spec.Targets[0].MatchAll) {
		res.Diagnostics.Add(ir.SeverityWarning, "FLUX_MULTI_TARGET_MANUAL", "targets",
			fmt.Sprintf("Flux HelmRelease represents a single release; %d cluster target overrides were not automatically fanned out.", len(spec.Targets)),
			"Use Flux Kustomization postBuild substitutions or per-cluster overlays to apply target overrides.")
	}

	hrDoc := helmReleaseDoc{
		APIVersion: "helm.toolkit.fluxcd.io/v2",
		Kind:       "HelmRelease",
		Metadata: objectMeta{
			Name:        name,
			Namespace:   controllerNS,
			Labels:      spec.Labels,
			Annotations: spec.Annotations,
		},
		Spec: hrSpec,
	}
	hrYAML, err := yamlutil.MarshalDocument(hrDoc)
	if err != nil {
		return nil, err
	}
	files = append(files, ir.GeneratedFile{
		Path:      "helmrelease.yaml",
		Content:   hrYAML,
		SchemaKey: "flux_helmrelease_v2",
	})
	resourcePaths = append(resourcePaths, "helmrelease.yaml")

	if opts.IncludeKustomization {
		kustYAML, err := yamlutil.BuildKustomizationYAML(resourcePaths)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:      "kustomization.yaml",
			Content:   kustYAML,
			SchemaKey: "kustomization_v1beta1",
		})
	}

	if opts.FluxIncludeFluxKustomization {
		gitSrc := strings.TrimSpace(opts.FluxGitSourceName)
		if gitSrc == "" {
			gitSrc = defaultNamespace
		}
		kpath := strings.TrimSpace(opts.FluxKustomizationPath)
		if kpath == "" {
			kpath = "./deploy/" + name
		}
		fkDoc := fluxKustomizationDoc{
			APIVersion: "kustomize.toolkit.fluxcd.io/v1",
			Kind:       "Kustomization",
			Metadata: objectMeta{
				Name:      name,
				Namespace: controllerNS,
			},
			Spec: fluxKustomizationSpec{
				Interval: interval,
				Path:     kpath,
				Prune:    true,
				SourceRef: fluxKustSourceRef{
					Kind: "GitRepository",
					Name: gitSrc,
				},
			},
		}
		fkYAML, err := yamlutil.MarshalDocument(fkDoc)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:      "flux-kustomization.yaml",
			Content:   fkYAML,
			SchemaKey: "flux_kustomization_v1",
		})
		res.Diagnostics.Add(ir.SeverityInfo, "FLUX_KUSTOMIZATION_PATH", "flux-kustomization.yaml",
			fmt.Sprintf("Flux Kustomization reconciles path %q from GitRepository %q; place it in your cluster sync directory rather than inside %s.", kpath, gitSrc, kpath), "")
	}

	res.Files = files
	return res, nil
}

func (a *Adapter) renderNonHelm(spec *ir.DeploymentSpec, opts ir.RenderOptions, res *ir.RenderResult) (*ir.RenderResult, error) {
	name := ir.ToDNS1123(spec.Name)
	controllerNS := spec.ControllerNamespace
	if controllerNS == "" {
		controllerNS = defaultNamespace
	}
	interval := spec.Sync.Interval
	if interval == "" {
		interval = "10m"
	}

	var files []ir.GeneratedFile
	var resourcePaths []string

	if opts.IncludeNamespace && spec.TargetNamespace != "" {
		nsYAML, err := yamlutil.BuildNamespaceYAML(spec.TargetNamespace)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:    "namespace.yaml",
			Content: nsYAML,
		})
		resourcePaths = append(resourcePaths, "namespace.yaml")
	}

	var secretRef *localObjectRef
	if spec.Source.AuthSecretRef != "" {
		secretRef = &localObjectRef{Name: spec.Source.AuthSecretRef}
		res.Diagnostics.Add(ir.SeverityInfo, "AUTH_SECRET_REF", "source.authSecretRef",
			fmt.Sprintf("Referenced credentials Secret %q in namespace %q.", spec.Source.AuthSecretRef, controllerNS),
			"Ensure the Secret exists with registry/repo credentials before reconciling.")
	}

	var srcRef fluxKustSourceRef
	switch spec.Source.Kind {
	case ir.SourceGit:
		f, err := emitGitRepository(spec, name, controllerNS, interval, secretRef)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
		resourcePaths = append(resourcePaths, f.Path)
		srcRef = fluxKustSourceRef{Kind: "GitRepository", Name: name}
	case ir.SourceOCI:
		f, err := emitOCIRepository(spec, name, controllerNS, interval, secretRef)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
		resourcePaths = append(resourcePaths, f.Path)
		srcRef = fluxKustSourceRef{Kind: "OCIRepository", Name: name}
	default:
		msg := fmt.Sprintf("Flux Kustomization/YAML requires a Git or OCI source (got %q)", spec.Source.Kind)
		res.Diagnostics.Add(ir.SeverityError, "FLUX_NON_HELM_SOURCE_UNSUPPORTED", "source.kind", msg, "")
		return res, fmt.Errorf("%s", msg)
	}

	kpath := strings.TrimSpace(spec.Source.GitPath)
	if kpath == "" || path.Clean(kpath) == "." {
		kpath = "."
	} else {
		kpath = "./" + strings.TrimPrefix(path.Clean(kpath), "./")
	}

	fkSpec := fluxKustomizationSpec{
		Interval:        interval,
		Timeout:         spec.Sync.Timeout,
		Suspend:         !spec.Sync.Automated,
		Path:            kpath,
		Prune:           spec.Sync.Prune,
		Force:           spec.Sync.Force,
		Wait:            spec.Sync.Wait,
		TargetNamespace: spec.TargetNamespace,
		SourceRef:       srcRef,
	}

	for _, dep := range spec.DependsOn {
		fkSpec.DependsOn = append(fkSpec.DependsOn, dependsOnRef{
			Name:      dep.Name,
			Namespace: dep.Namespace,
		})
	}

	if spec.EffectiveWorkloadKind() == ir.WorkloadKustomize && spec.Kustomize != nil && !spec.Kustomize.IsEmpty() {
		fkSpec.NamePrefix = spec.Kustomize.NamePrefix
		fkSpec.NameSuffix = spec.Kustomize.NameSuffix
		fkSpec.Components = spec.Kustomize.Components
		if len(spec.Kustomize.CommonLabels) > 0 || len(spec.Kustomize.CommonAnnotations) > 0 {
			fkSpec.CommonMetadata = &fluxCommonMetadata{
				Labels:      spec.Kustomize.CommonLabels,
				Annotations: spec.Kustomize.CommonAnnotations,
			}
		}
		for _, img := range spec.Kustomize.Images {
			fkSpec.Images = append(fkSpec.Images, fluxKustomizeImage{
				Name:    img.Name,
				NewName: img.NewName,
				NewTag:  img.NewTag,
				Digest:  img.Digest,
			})
		}
	}

	if spec.Sync.CreateNamespace {
		res.Diagnostics.Add(ir.SeverityInfo, "FLUX_KUSTOMIZE_CREATE_NS", "sync.createNamespace",
			"Flux Kustomization does not automatically create targetNamespace; include a Namespace manifest or pass --include-namespace.", "")
	}
	if spec.EffectiveWorkloadKind() == ir.WorkloadRawYAML {
		res.Diagnostics.Add(ir.SeverityInfo, "FLUX_RAW_YAML_KUSTOMIZATION", "workloadKind",
			"Flux reconciles plain YAML directories directly through a Flux Kustomization resource (auto-generating kustomization.yaml in cluster).", "")
	}
	if len(spec.IgnoreDifferences) > 0 {
		res.Diagnostics.Add(ir.SeverityLossy, "FLUX_KUSTOMIZE_IGNORE_DIFF_UNSUPPORTED", "ignoreDifferences",
			"Argo/Fleet ignoreDifferences cannot be directly translated to Flux Kustomization without strategic merge patches.",
			"Add spec.patches entries or ignore annotation rules manually on Flux Kustomization.")
	}
	if spec.RawYAML != nil && (spec.RawYAML.Include != "" || spec.RawYAML.Exclude != "" || len(spec.RawYAML.Overlays) > 0) {
		res.Diagnostics.Add(ir.SeverityLossy, "FLUX_RAW_YAML_FILTERS_UNSUPPORTED", "rawYaml",
			"Directory include/exclude globs and Fleet overlays have no direct Flux Kustomization field.",
			"Use a kustomization.yaml file in the repository to select/overlay files explicitly.")
	}
	if len(spec.Targets) > 0 && !(len(spec.Targets) == 1 && spec.Targets[0].MatchAll) {
		res.Diagnostics.Add(ir.SeverityWarning, "FLUX_MULTI_TARGET_MANUAL", "targets",
			fmt.Sprintf("Flux Kustomization targets a single cluster context; %d cluster target overrides were not fanned out.", len(spec.Targets)),
			"Use Flux Kustomization postBuild substitutions or per-cluster overlays.")
	}

	fkDoc := fluxKustomizationDoc{
		APIVersion: "kustomize.toolkit.fluxcd.io/v1",
		Kind:       "Kustomization",
		Metadata: objectMeta{
			Name:        name,
			Namespace:   controllerNS,
			Labels:      spec.Labels,
			Annotations: spec.Annotations,
		},
		Spec: fkSpec,
	}
	fkYAML, err := yamlutil.MarshalDocument(fkDoc)
	if err != nil {
		return nil, err
	}
	files = append(files, ir.GeneratedFile{
		Path:      "flux-kustomization.yaml",
		Content:   fkYAML,
		SchemaKey: "flux_kustomization_v1",
	})
	resourcePaths = append(resourcePaths, "flux-kustomization.yaml")

	if opts.IncludeKustomization {
		kustYAML, err := yamlutil.BuildKustomizationYAML(resourcePaths)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:      "kustomization.yaml",
			Content:   kustYAML,
			SchemaKey: "kustomization_v1beta1",
		})
	}

	res.Files = files
	return res, nil
}

func emitOCIRepository(spec *ir.DeploymentSpec, name, controllerNS, interval string, secretRef *localObjectRef) (ir.GeneratedFile, error) {
	var ref *ociRef
	if v := strings.TrimSpace(spec.Source.Version); v != "" {
		switch {
		case strings.HasPrefix(v, "sha256:"):
			ref = &ociRef{Digest: v}
		case yamlutil.IsSemverRange(v):
			ref = &ociRef{Semver: v}
		default:
			ref = &ociRef{Tag: v}
		}
	}
	ociDoc := ociRepositoryDoc{
		APIVersion: "source.toolkit.fluxcd.io/v1",
		Kind:       "OCIRepository",
		Metadata: objectMeta{
			Name:      name,
			Namespace: controllerNS,
		},
		Spec: ociRepositorySpec{
			Interval:  interval,
			URL:       spec.Source.FullOCIURL(),
			Ref:       ref,
			SecretRef: secretRef,
			Insecure:  spec.Source.InsecureSkipTLS,
		},
	}
	content, err := yamlutil.MarshalDocument(ociDoc)
	if err != nil {
		return ir.GeneratedFile{}, err
	}
	return ir.GeneratedFile{
		Path:      "ocirepository.yaml",
		Content:   content,
		SchemaKey: "flux_ocirepository_v1",
	}, nil
}

func emitGitRepository(spec *ir.DeploymentSpec, name, controllerNS, interval string, secretRef *localObjectRef) (ir.GeneratedFile, error) {
	ref := &gitRef{Branch: "main"}
	if gr := strings.TrimSpace(spec.Source.GitRef); gr != "" {
		if strings.HasPrefix(gr, "refs/tags/") {
			ref = &gitRef{Tag: strings.TrimPrefix(gr, "refs/tags/")}
		} else {
			ref = &gitRef{Branch: strings.TrimPrefix(gr, "refs/heads/")}
		}
	}
	gitDoc := gitRepositoryDoc{
		APIVersion: "source.toolkit.fluxcd.io/v1",
		Kind:       "GitRepository",
		Metadata: objectMeta{
			Name:      name,
			Namespace: controllerNS,
		},
		Spec: gitRepositorySpec{
			Interval:  interval,
			URL:       spec.Source.RepoURL,
			Ref:       ref,
			SecretRef: secretRef,
		},
	}
	content, err := yamlutil.MarshalDocument(gitDoc)
	if err != nil {
		return ir.GeneratedFile{}, err
	}
	return ir.GeneratedFile{
		Path:      "gitrepository.yaml",
		Content:   content,
		SchemaKey: "flux_gitrepository_v1",
	}, nil
}

type fluxKustomizationDoc struct {
	APIVersion string                `yaml:"apiVersion"`
	Kind       string                `yaml:"kind"`
	Metadata   objectMeta            `yaml:"metadata"`
	Spec       fluxKustomizationSpec `yaml:"spec"`
}

type fluxKustomizationSpec struct {
	Interval        string               `yaml:"interval"`
	Timeout         string               `yaml:"timeout,omitempty"`
	Suspend         bool                 `yaml:"suspend,omitempty"`
	Path            string               `yaml:"path,omitempty"`
	Prune           bool                 `yaml:"prune"`
	Force           bool                 `yaml:"force,omitempty"`
	Wait            *bool                `yaml:"wait,omitempty"`
	TargetNamespace string               `yaml:"targetNamespace,omitempty"`
	SourceRef       fluxKustSourceRef    `yaml:"sourceRef"`
	DependsOn       []dependsOnRef       `yaml:"dependsOn,omitempty"`
	NamePrefix      string               `yaml:"namePrefix,omitempty"`
	NameSuffix      string               `yaml:"nameSuffix,omitempty"`
	Components      []string             `yaml:"components,omitempty"`
	CommonMetadata  *fluxCommonMetadata  `yaml:"commonMetadata,omitempty"`
	Images          []fluxKustomizeImage `yaml:"images,omitempty"`
}

type fluxKustSourceRef struct {
	Kind      string `yaml:"kind"`
	Name      string `yaml:"name"`
	Namespace string `yaml:"namespace,omitempty"`
}

type fluxCommonMetadata struct {
	Labels      map[string]string `yaml:"labels,omitempty"`
	Annotations map[string]string `yaml:"annotations,omitempty"`
}

type fluxKustomizeImage struct {
	Name    string `yaml:"name"`
	NewName string `yaml:"newName,omitempty"`
	NewTag  string `yaml:"newTag,omitempty"`
	Digest  string `yaml:"digest,omitempty"`
}

func buildInstallSpec(sync ir.SyncPolicy) *installSpec {
	inst := &installSpec{
		CreateNamespace:         sync.CreateNamespace,
		CRDs:                    string(sync.CRDPolicy),
		DisableHooks:            sync.DisableHooks,
		DisableSchemaValidation: sync.SkipSchemaValidation,
	}
	if sync.Wait != nil && !*sync.Wait {
		inst.DisableWait = true
	}
	if sync.ServerSideApply {
		ssa := true
		inst.ServerSideApply = &ssa
	}
	if sync.Retries > 0 {
		inst.Remediation = &installRemediation{Retries: sync.Retries}
	}
	if !inst.CreateNamespace && inst.CRDs == "" && !inst.DisableHooks && !inst.DisableWait &&
		!inst.DisableSchemaValidation && inst.ServerSideApply == nil && inst.Remediation == nil {
		return nil
	}
	return inst
}

func buildUpgradeSpec(sync ir.SyncPolicy) *upgradeSpec {
	upg := &upgradeSpec{
		CRDs:                    string(sync.CRDPolicy),
		Force:                   sync.Force,
		CleanupOnFail:           sync.Atomic,
		DisableHooks:            sync.DisableHooks,
		DisableSchemaValidation: sync.SkipSchemaValidation,
	}
	if sync.Wait != nil && !*sync.Wait {
		upg.DisableWait = true
	}
	if sync.ServerSideApply {
		upg.ServerSideApply = "enabled"
	}
	if sync.Retries > 0 {
		upg.Remediation = &upgradeRemediation{Retries: sync.Retries}
	}
	if upg.CRDs == "" && !upg.Force && !upg.CleanupOnFail && !upg.DisableHooks &&
		!upg.DisableWait && !upg.DisableSchemaValidation && upg.ServerSideApply == "" && upg.Remediation == nil {
		return nil
	}
	return upg
}
