package fleet

import (
	"fmt"
	"maps"
	"path"
	"strings"

	"sextant/internal/formats/yamlutil"
	"sextant/internal/ir"
)

const defaultNamespace = "fleet-default"

// BundleAdapter renders canonical DeploymentSpecs into Rancher Fleet fleet.yaml (+ optional GitRepo).
type BundleAdapter struct{}

// HelmOpAdapter renders canonical DeploymentSpecs into Rancher Fleet HelmOp CRDs.
type HelmOpAdapter struct{}

// NewBundleAdapter returns the Rancher Fleet GitOps bundle (fleet.yaml) adapter.
func NewBundleAdapter() *BundleAdapter { return &BundleAdapter{} }

// NewHelmOpAdapter returns the Rancher Fleet HelmOp CRD adapter.
func NewHelmOpAdapter() *HelmOpAdapter { return &HelmOpAdapter{} }

func (a *BundleAdapter) Format() ir.Format { return ir.FormatFleetBundle }

func (a *BundleAdapter) DisplayName() string { return "Rancher Fleet (fleet.yaml)" }

func (a *BundleAdapter) Description() string {
	return "Rancher Fleet GitOps bundle (fleet.yaml + optional values.yaml and GitRepo CRD)"
}

func (a *HelmOpAdapter) Format() ir.Format { return ir.FormatFleetHelmOp }

func (a *HelmOpAdapter) DisplayName() string { return "Rancher Fleet (HelmOp)" }

func (a *HelmOpAdapter) Description() string {
	return "Rancher Fleet HelmOp CRD (fleet.cattle.io/v1alpha1) for direct Helm/OCI deployment"
}

type objectMeta struct {
	Name        string            `yaml:"name"`
	Namespace   string            `yaml:"namespace,omitempty"`
	Labels      map[string]string `yaml:"labels,omitempty"`
	Annotations map[string]string `yaml:"annotations,omitempty"`
}

type bundleFields struct {
	DefaultNamespace string            `yaml:"defaultNamespace,omitempty"`
	CreateNamespace  bool              `yaml:"createNamespace,omitempty"`
	Helm             *helmOptions      `yaml:"helm,omitempty"`
	Kustomize        *kustomizeOptions `yaml:"kustomize,omitempty"`
	YAML             *yamlOptions      `yaml:"yaml,omitempty"`
	CorrectDrift     *correctDriftSpec `yaml:"correctDrift,omitempty"`
	DependsOn        []dependsOnItem   `yaml:"dependsOn,omitempty"`
	Diff             *diffSpec         `yaml:"diff,omitempty"`
}

type kustomizeOptions struct {
	Dir string `yaml:"dir,omitempty"`
}

type yamlOptions struct {
	Overlays []string `yaml:"overlays,omitempty"`
}

type helmOptions struct {
	ReleaseName          string          `yaml:"releaseName,omitempty"`
	Repo                 string          `yaml:"repo,omitempty"`
	Chart                string          `yaml:"chart,omitempty"`
	Version              string          `yaml:"version,omitempty"`
	Values               map[string]any  `yaml:"values,omitempty"`
	ValuesFiles          []string        `yaml:"valuesFiles,omitempty"`
	ValuesFrom           []valuesFromRef `yaml:"valuesFrom,omitempty"`
	Atomic               bool            `yaml:"atomic,omitempty"`
	Force                bool            `yaml:"force,omitempty"`
	TimeoutSeconds       int             `yaml:"timeoutSeconds,omitempty"`
	SkipSchemaValidation bool            `yaml:"skipSchemaValidation,omitempty"`
	WaitForJobs          bool            `yaml:"waitForJobs,omitempty"`
}

type valuesFromRef struct {
	ConfigMapKeyRef *keyRef `yaml:"configMapKeyRef,omitempty"`
	SecretKeyRef    *keyRef `yaml:"secretKeyRef,omitempty"`
}

type keyRef struct {
	Name      string `yaml:"name,omitempty"`
	Key       string `yaml:"key,omitempty"`
	Namespace string `yaml:"namespace,omitempty"`
}

type correctDriftSpec struct {
	Enabled bool `yaml:"enabled"`
}

type dependsOnItem struct {
	Name     string           `yaml:"name,omitempty"`
	Selector *clusterSelector `yaml:"selector,omitempty"`
}

type diffSpec struct {
	ComparePatches []comparePatch `yaml:"comparePatches,omitempty"`
}

type comparePatch struct {
	APIVersion   string   `yaml:"apiVersion,omitempty"`
	Kind         string   `yaml:"kind,omitempty"`
	Name         string   `yaml:"name,omitempty"`
	Namespace    string   `yaml:"namespace,omitempty"`
	JSONPointers []string `yaml:"jsonPointers,omitempty"`
}

type clusterSelector struct {
	MatchLabels map[string]string `yaml:"matchLabels,omitempty"`
}

type bundleTarget struct {
	Name             string           `yaml:"name,omitempty"`
	ClusterName      string           `yaml:"clusterName,omitempty"`
	ClusterGroup     string           `yaml:"clusterGroup,omitempty"`
	ClusterSelector  *clusterSelector `yaml:"clusterSelector,omitempty"`
	DefaultNamespace string           `yaml:"defaultNamespace,omitempty"`
	Helm             *helmOptions     `yaml:"helm,omitempty"`
	DoNotDeploy      bool             `yaml:"doNotDeploy,omitempty"`
}

type fleetYAMLDoc struct {
	Name                 string            `yaml:"name,omitempty"`
	Labels               map[string]string `yaml:"labels,omitempty"`
	DefaultNamespace     string            `yaml:"defaultNamespace,omitempty"`
	CreateNamespace      bool              `yaml:"createNamespace,omitempty"`
	Helm                 *helmOptions      `yaml:"helm,omitempty"`
	Kustomize            *kustomizeOptions `yaml:"kustomize,omitempty"`
	YAML                 *yamlOptions      `yaml:"yaml,omitempty"`
	CorrectDrift         *correctDriftSpec `yaml:"correctDrift,omitempty"`
	DependsOn            []dependsOnItem   `yaml:"dependsOn,omitempty"`
	Diff                 *diffSpec         `yaml:"diff,omitempty"`
	TargetCustomizations []bundleTarget    `yaml:"targetCustomizations,omitempty"`
}

type gitRepoDoc struct {
	APIVersion string      `yaml:"apiVersion"`
	Kind       string      `yaml:"kind"`
	Metadata   objectMeta  `yaml:"metadata"`
	Spec       gitRepoSpec `yaml:"spec"`
}

type gitRepoSpec struct {
	Repo                  string            `yaml:"repo"`
	Branch                string            `yaml:"branch,omitempty"`
	Paths                 []string          `yaml:"paths,omitempty"`
	PollingInterval       string            `yaml:"pollingInterval,omitempty"`
	CorrectDrift          *correctDriftSpec `yaml:"correctDrift,omitempty"`
	HelmSecretName        string            `yaml:"helmSecretName,omitempty"`
	InsecureSkipTLSVerify bool              `yaml:"insecureSkipTLSVerify,omitempty"`
	TargetNamespace       string            `yaml:"targetNamespace,omitempty"`
}

type helmOpDoc struct {
	APIVersion string     `yaml:"apiVersion"`
	Kind       string     `yaml:"kind"`
	Metadata   objectMeta `yaml:"metadata"`
	Spec       helmOpSpec `yaml:"spec"`
}

type helmOpSpec struct {
	Labels                map[string]string `yaml:"labels,omitempty"`
	DefaultNamespace      string            `yaml:"defaultNamespace,omitempty"`
	CreateNamespace       bool              `yaml:"createNamespace,omitempty"`
	Helm                  *helmOptions      `yaml:"helm,omitempty"`
	CorrectDrift          *correctDriftSpec `yaml:"correctDrift,omitempty"`
	DependsOn             []dependsOnItem   `yaml:"dependsOn,omitempty"`
	Diff                  *diffSpec         `yaml:"diff,omitempty"`
	PollingInterval       string            `yaml:"pollingInterval,omitempty"`
	HelmSecretName        string            `yaml:"helmSecretName,omitempty"`
	InsecureSkipTLSVerify bool              `yaml:"insecureSkipTLSVerify,omitempty"`
	Targets               []bundleTarget    `yaml:"targets,omitempty"`
}

// Render generates a Rancher Fleet fleet.yaml bundle and optional values.yaml / gitrepo.yaml.
func (a *BundleAdapter) Render(spec *ir.DeploymentSpec, opts ir.RenderOptions) (*ir.RenderResult, error) {
	res := &ir.RenderResult{Format: ir.FormatFleetBundle}
	if err := spec.Validate(); err != nil {
		res.Diagnostics.Add(ir.SeverityError, "INVALID_SPEC", "", err.Error(), "")
		return res, err
	}
	if spec.Source.Kind == ir.SourceLocal {
		msg := fmt.Sprintf("Fleet GitOps bundle cannot point to local path %q unless it lives inside a Git repository", spec.Source.LocalPath)
		res.Diagnostics.Add(ir.SeverityError, "LOCAL_SOURCE_UNSUPPORTED", "source.localPath", msg, "Use a Helm repo, OCI registry, or relative Git path inside the Fleet GitRepo.")
		return res, fmt.Errorf("%s", msg)
	}

	name := ir.ToDNS1123(spec.Name)
	controllerNS := spec.ControllerNamespace
	if controllerNS == "" {
		controllerNS = defaultNamespace
	}

	values, err := spec.EffectiveValues()
	if err != nil {
		return nil, err
	}

	bf, err := buildBundleFields(spec, values, opts.FleetSeparateValuesFile, opts.FleetBundlePath, opts.FleetDependsOnSelectors, &res.Diagnostics)
	if err != nil {
		return nil, err
	}
	emitCommonFleetDiagnostics(spec, &res.Diagnostics)

	var files []ir.GeneratedFile
	if opts.IncludeNamespace && spec.TargetNamespace != "" {
		nsYAML, err := yamlutil.BuildNamespaceYAML(spec.TargetNamespace)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:    "namespace.yaml",
			Content: nsYAML,
		})
	}

	doc := fleetYAMLDoc{
		Name:                 name,
		Labels:               spec.Labels,
		DefaultNamespace:     bf.DefaultNamespace,
		CreateNamespace:      bf.CreateNamespace,
		Helm:                 bf.Helm,
		Kustomize:            bf.Kustomize,
		YAML:                 bf.YAML,
		CorrectDrift:         bf.CorrectDrift,
		DependsOn:            bf.DependsOn,
		Diff:                 bf.Diff,
		TargetCustomizations: buildTargets(spec.Targets),
	}

	if opts.FleetSeparateValuesFile && spec.EffectiveWorkloadKind() == ir.WorkloadHelm && len(values) > 0 {
		valYAML, err := yamlutil.MarshalDocument(values)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:    "values.yaml",
			Content: valYAML,
		})
	}

	fleetYAML, err := yamlutil.MarshalDocument(doc)
	if err != nil {
		return nil, err
	}
	files = append(files, ir.GeneratedFile{
		Path:      "fleet.yaml",
		Content:   fleetYAML,
		SchemaKey: "fleet_fleetyaml",
	})

	if opts.FleetIncludeGitRepo {
		repoURL := opts.FleetGitRepoURL
		if repoURL == "" {
			if spec.Source.Kind == ir.SourceGit {
				repoURL = spec.Source.RepoURL
			} else {
				repoURL = "https://github.com/example/fleet-bundles"
				res.Diagnostics.Add(ir.SeverityWarning, "FLEET_PLACEHOLDER_GITREPO_URL", "gitRepo.spec.repo",
					"No --fleet-gitrepo-url specified; emitted placeholder repository URL in gitrepo.yaml.",
					"Update spec.repo in gitrepo.yaml to point at the Git repo containing fleet.yaml.")
			}
		}
		branch := opts.FleetGitBranch
		if branch == "" && spec.Source.Kind == ir.SourceGit && spec.Source.GitRef != "" {
			branch = strings.TrimPrefix(spec.Source.GitRef, "refs/heads/")
		}
		if branch == "" {
			branch = "main"
		}
		bundlePath := opts.FleetBundlePath
		if (bundlePath == "" || bundlePath == ".") && spec.EffectiveWorkloadKind() == ir.WorkloadRawYAML && spec.Source.GitPath != "" {
			bundlePath = spec.Source.GitPath
		}
		if bundlePath == "" {
			bundlePath = "."
		}
		grDoc := gitRepoDoc{
			APIVersion: "fleet.cattle.io/v1alpha1",
			Kind:       "GitRepo",
			Metadata: objectMeta{
				Name:      name,
				Namespace: controllerNS,
			},
			Spec: gitRepoSpec{
				Repo:                  repoURL,
				Branch:                branch,
				Paths:                 []string{bundlePath},
				PollingInterval:       spec.Sync.Interval,
				CorrectDrift:          bf.CorrectDrift,
				HelmSecretName:        spec.Source.AuthSecretRef,
				InsecureSkipTLSVerify: spec.Source.InsecureSkipTLS,
				// Do not set GitRepo.spec.targetNamespace alongside fleet.yaml defaultNamespace:
				// Fleet's GitRepo targetNamespace acts as a strict namespace jail that rejects
				// cluster-scoped objects (ClusterRole, ClusterRoleBinding, CRDs).
			},
		}
		grYAML, err := yamlutil.MarshalDocument(grDoc)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:      "gitrepo.yaml",
			Content:   grYAML,
			SchemaKey: "fleet_gitrepo_v1alpha1",
		})
	}

	if spec.Source.AuthSecretRef != "" && !opts.FleetIncludeGitRepo {
		res.Diagnostics.Add(ir.SeverityWarning, "FLEET_AUTH_IN_GITREPO", "source.authSecretRef",
			fmt.Sprintf("Bundle fleet.yaml does not hold registry credentials; set helmSecretName: %q on the parent Fleet GitRepo CRD.", spec.Source.AuthSecretRef),
			"Pass --fleet-gitrepo to generate the parent GitRepo manifest alongside fleet.yaml.")
	}

	res.Files = files
	return res, nil
}

// Render generates a Rancher Fleet HelmOp CRD manifest.
func (a *HelmOpAdapter) Render(spec *ir.DeploymentSpec, opts ir.RenderOptions) (*ir.RenderResult, error) {
	res := &ir.RenderResult{Format: ir.FormatFleetHelmOp}
	if err := spec.Validate(); err != nil {
		res.Diagnostics.Add(ir.SeverityError, "INVALID_SPEC", "", err.Error(), "")
		return res, err
	}
	if spec.EffectiveWorkloadKind() != ir.WorkloadHelm {
		msg := fmt.Sprintf("Fleet HelmOp only deploys Helm charts; use the 'fleet' (fleet.yaml) format for %s bundles", spec.EffectiveWorkloadKind())
		res.Diagnostics.Add(ir.SeverityError, "HELMOP_NON_HELM_UNSUPPORTED", "workloadKind", msg, "Switch target format to 'flux', 'argocd', or 'fleet' (fleet.yaml).")
		return res, fmt.Errorf("%s", msg)
	}
	if spec.Source.Kind == ir.SourceGit || spec.Source.Kind == ir.SourceLocal {
		msg := fmt.Sprintf("Fleet HelmOp only supports HTTP/S or OCI Helm repositories (got %q source)", spec.Source.Kind)
		res.Diagnostics.Add(ir.SeverityError, "HELMOP_SOURCE_UNSUPPORTED", "source.kind", msg, "Use the 'fleet' (fleet.yaml) format for Git-hosted charts.")
		return res, fmt.Errorf("%s", msg)
	}

	name := ir.ToDNS1123(spec.Name)
	controllerNS := spec.ControllerNamespace
	if controllerNS == "" {
		controllerNS = defaultNamespace
	}

	values, err := spec.EffectiveValues()
	if err != nil {
		return nil, err
	}

	bf, err := buildBundleFields(spec, values, false, "", opts.FleetDependsOnSelectors, &res.Diagnostics)
	if err != nil {
		return nil, err
	}
	emitCommonFleetDiagnostics(spec, &res.Diagnostics)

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

	if spec.Source.AuthSecretRef != "" {
		res.Diagnostics.Add(ir.SeverityInfo, "AUTH_SECRET_REF", "source.authSecretRef",
			fmt.Sprintf("Set spec.helmSecretName to %q in namespace %q.", spec.Source.AuthSecretRef, controllerNS), "")
	}

	targets := buildTargets(spec.Targets)
	if len(targets) == 0 && opts.FleetDefaultAllClusters {
		targets = []bundleTarget{{
			Name:            "all-clusters",
			ClusterSelector: &clusterSelector{},
		}}
		res.Diagnostics.Add(ir.SeverityInfo, "FLEET_DEFAULT_ALL_CLUSTERS", "spec.targets",
			"Added match-all clusterSelector: {} so HelmOp schedules across workspace clusters automatically.", "")
	}

	doc := helmOpDoc{
		APIVersion: "fleet.cattle.io/v1alpha1",
		Kind:       "HelmOp",
		Metadata: objectMeta{
			Name:        name,
			Namespace:   controllerNS,
			Labels:      spec.Labels,
			Annotations: spec.Annotations,
		},
		Spec: helmOpSpec{
			Labels:                spec.Labels,
			DefaultNamespace:      bf.DefaultNamespace,
			CreateNamespace:       bf.CreateNamespace,
			Helm:                  bf.Helm,
			CorrectDrift:          bf.CorrectDrift,
			DependsOn:             bf.DependsOn,
			Diff:                  bf.Diff,
			PollingInterval:       spec.Sync.Interval,
			HelmSecretName:        spec.Source.AuthSecretRef,
			InsecureSkipTLSVerify: spec.Source.InsecureSkipTLS,
			Targets:               targets,
		},
	}

	hopYAML, err := yamlutil.MarshalDocument(doc)
	if err != nil {
		return nil, err
	}
	files = append(files, ir.GeneratedFile{
		Path:      "helmop.yaml",
		Content:   hopYAML,
		SchemaKey: "fleet_helmop_v1alpha1",
	})
	resourcePaths = append(resourcePaths, "helmop.yaml")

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

func relativeToBundlePath(gitPath, bundlePath string) string {
	gp := strings.TrimSpace(gitPath)
	if gp == "" || path.Clean(gp) == "." {
		gp = "."
	} else {
		gp = strings.TrimPrefix(path.Clean(gp), "./")
	}

	bp := strings.TrimSpace(bundlePath)
	if bp == "" || path.Clean(bp) == "." {
		return gp
	}
	bp = strings.TrimPrefix(path.Clean(bp), "./")

	if gp == bp {
		return "."
	}
	if rest, ok := strings.CutPrefix(gp, bp+"/"); ok && rest != "" {
		return rest
	}
	return gp
}

func buildBundleFields(spec *ir.DeploymentSpec, values map[string]any, separateValuesFile bool, bundlePath string, dependsOnSelectors []map[string]string, diags *ir.Diagnostics) (bundleFields, error) {
	bf := bundleFields{
		DefaultNamespace: spec.TargetNamespace,
		CreateNamespace:  spec.Sync.CreateNamespace,
	}

	if spec.Sync.SelfHeal {
		bf.CorrectDrift = &correctDriftSpec{Enabled: true}
	}
	for _, dep := range spec.DependsOn {
		bf.DependsOn = append(bf.DependsOn, dependsOnItem{Name: dep.Name})
	}
	for _, sel := range dependsOnSelectors {
		if len(sel) > 0 {
			bf.DependsOn = append(bf.DependsOn, dependsOnItem{Selector: &clusterSelector{MatchLabels: maps.Clone(sel)}})
		}
	}
	if len(spec.IgnoreDifferences) > 0 {
		var patches []comparePatch
		for _, r := range spec.IgnoreDifferences {
			if len(r.JQPathExpressions) > 0 || len(r.ManagedFieldsManagers) > 0 {
				diags.Add(ir.SeverityLossy, "FLEET_DIFF_UNSUPPORTED_MATCHER", "ignoreDifferences",
					fmt.Sprintf("Rancher Fleet diff.comparePatches for %s only supports jsonPointers/operations; jqPathExpressions/managedFieldsManagers cannot be translated directly.", r.Kind),
					"Convert jqPathExpressions to explicit JSON Pointers or operations in diff.comparePatches.")
			}
			if len(r.JSONPointers) == 0 {
				continue
			}
			apiVer := r.Version
			if r.Group != "" && r.Version != "" {
				apiVer = r.Group + "/" + r.Version
			} else if r.Group != "" {
				apiVer = r.Group
			}
			patches = append(patches, comparePatch{
				APIVersion:   apiVer,
				Kind:         r.Kind,
				Name:         r.Name,
				Namespace:    r.Namespace,
				JSONPointers: r.JSONPointers,
			})
		}
		if len(patches) > 0 {
			bf.Diff = &diffSpec{ComparePatches: patches}
		}
	}

	switch spec.EffectiveWorkloadKind() {
	case ir.WorkloadKustomize:
		bf.Kustomize = &kustomizeOptions{Dir: relativeToBundlePath(spec.Source.GitPath, bundlePath)}
		if spec.Kustomize != nil && !spec.Kustomize.IsEmpty() {
			diags.Add(ir.SeverityLossy, "FLEET_KUSTOMIZE_OVERRIDES_IN_FILE", "kustomize",
				"Rancher Fleet does not configure Flux/Argo inline Kustomize overrides (namePrefix, images, commonLabels) in fleet.yaml.",
				"Place those settings inside the repository's kustomization.yaml file.")
		}
		if spec.Source.Kind == ir.SourceOCI {
			diags.Add(ir.SeverityWarning, "FLEET_OCI_NON_HELM_UNSUPPORTED", "source.kind",
				"Rancher Fleet bundles track Git repositories via GitRepo rather than non-Helm OCI artifacts.",
				"Host the Kustomize directory inside a Git repository referenced by gitrepo.yaml.")
		}
		return bf, nil

	case ir.WorkloadRawYAML:
		if spec.RawYAML != nil && len(spec.RawYAML.Overlays) > 0 {
			bf.YAML = &yamlOptions{Overlays: spec.RawYAML.Overlays}
		}
		if spec.RawYAML != nil && (spec.RawYAML.Include != "" || spec.RawYAML.Exclude != "") {
			diags.Add(ir.SeverityLossy, "FLEET_YAML_GLOB_UNSUPPORTED", "rawYaml",
				"Argo directory include/exclude globs have no direct field in Fleet fleet.yaml.",
				"Organize manifests into explicit bundle directories or Fleet yaml.overlays.")
		}
		if spec.Source.Kind == ir.SourceOCI {
			diags.Add(ir.SeverityWarning, "FLEET_OCI_NON_HELM_UNSUPPORTED", "source.kind",
				"Rancher Fleet bundles track Git repositories via GitRepo rather than non-Helm OCI artifacts.",
				"Host the YAML manifests inside a Git repository referenced by gitrepo.yaml.")
		}
		return bf, nil
	}

	helm := &helmOptions{
		ReleaseName:          spec.EffectiveReleaseName(),
		Atomic:               spec.Sync.Atomic,
		Force:                spec.Sync.Force,
		SkipSchemaValidation: spec.Sync.SkipSchemaValidation,
	}

	if spec.Sync.Wait != nil && *spec.Sync.Wait {
		helm.WaitForJobs = true
	}

	if spec.Sync.Timeout != "" {
		sec, err := yamlutil.ParseDurationSeconds(spec.Sync.Timeout)
		if err != nil {
			return bundleFields{}, fmt.Errorf("sync.timeout: %w", err)
		}
		helm.TimeoutSeconds = sec
	}

	switch spec.Source.Kind {
	case ir.SourceHelmRepo:
		helm.Repo = spec.Source.RepoURL
		helm.Chart = spec.Source.Chart
		helm.Version = spec.Source.Version
	case ir.SourceOCI:
		helm.Repo = spec.Source.FullOCIURL()
		helm.Version = spec.Source.Version
	case ir.SourceGit:
		helm.Chart = relativeToBundlePath(spec.Source.GitPath, bundlePath)
	}

	if separateValuesFile && len(values) > 0 {
		helm.ValuesFiles = append([]string{"values.yaml"}, spec.ValuesFiles...)
	} else {
		helm.Values = values
		helm.ValuesFiles = append([]string(nil), spec.ValuesFiles...)
	}

	for _, vf := range spec.ValuesFrom {
		ref := &keyRef{
			Name:      vf.Name,
			Key:       vf.ValuesKey,
			Namespace: vf.Namespace,
		}
		switch strings.ToLower(vf.Kind) {
		case "configmap":
			helm.ValuesFrom = append(helm.ValuesFrom, valuesFromRef{ConfigMapKeyRef: ref})
		case "secret":
			helm.ValuesFrom = append(helm.ValuesFrom, valuesFromRef{SecretKeyRef: ref})
		default:
			diags.Add(ir.SeverityWarning, "FLEET_UNKNOWN_VALUES_FROM_KIND", "valuesFrom",
				fmt.Sprintf("Skipped unsupported valuesFrom kind %q (expected ConfigMap or Secret).", vf.Kind), "")
		}
		if vf.TargetPath != "" {
			diags.Add(ir.SeverityLossy, "FLEET_VALUES_FROM_TARGET_PATH", "valuesFrom.targetPath",
				fmt.Sprintf("Fleet valuesFrom does not support Flux targetPath %q; referenced file is merged at root.", vf.TargetPath), "")
		}
	}

	bf.Helm = helm
	return bf, nil
}

func buildTargets(targets []ir.TargetOverride) []bundleTarget {
	if len(targets) == 0 {
		return nil
	}
	out := make([]bundleTarget, 0, len(targets))
	for _, t := range targets {
		bt := bundleTarget{
			Name:             t.Name,
			ClusterName:      t.ClusterName,
			ClusterGroup:     t.ClusterGroup,
			DefaultNamespace: t.Namespace,
		}
		if t.MatchAll {
			bt.ClusterSelector = &clusterSelector{}
		} else if len(t.ClusterSelector) > 0 {
			bt.ClusterSelector = &clusterSelector{MatchLabels: t.ClusterSelector}
		}
		if len(t.Values) > 0 {
			bt.Helm = &helmOptions{Values: t.Values}
		}
		bt.DoNotDeploy = t.DoNotDeploy
		out = append(out, bt)
	}
	return out
}

func emitCommonFleetDiagnostics(spec *ir.DeploymentSpec, diags *ir.Diagnostics) {
	if spec.EffectiveWorkloadKind() == ir.WorkloadHelm {
		if spec.Sync.CRDPolicy == ir.CRDPolicySkip {
			diags.Add(ir.SeverityWarning, "FLEET_SKIP_CRDS_UNSUPPORTED", "sync.crdPolicy",
				"Rancher Fleet does not expose a direct skipCRDs option on helm options.", "")
		}
		if spec.Sync.DisableHooks {
			diags.Add(ir.SeverityWarning, "FLEET_DISABLE_HOOKS_UNSUPPORTED", "sync.disableHooks",
				"Rancher Fleet does not expose a Helm disableHooks flag.", "")
		}
	}
	if spec.Sync.ServerSideApply && spec.SourceFormat != ir.FormatFleetBundle && spec.SourceFormat != ir.FormatFleetHelmOp {
		diags.Add(ir.SeverityWarning, "FLEET_SSA_INTERNAL", "sync.serverSideApply",
			"Rancher Fleet manages apply strategy internally and has no per-bundle serverSideApply toggle.", "")
	}
	if spec.Sync.Retries > 0 {
		diags.Add(ir.SeverityWarning, "FLEET_RETRIES_UNSUPPORTED", "sync.retries",
			"Rancher Fleet uses continuous controller reconciliation rather than a fixed Helm retry counter.", "")
	}
}
