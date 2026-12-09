package argo

import (
	"fmt"
	"maps"
	"strings"

	"sextant/internal/formats/yamlutil"
	"sextant/internal/ir"
)

const (
	defaultNamespace = "argocd"
	defaultProject   = "default"
	defaultServer    = "https://kubernetes.default.svc"
	defaultFinalizer = "resources-finalizer.argocd.argoproj.io"
)

// Adapter renders canonical DeploymentSpecs into Argo CD Application / ApplicationSet manifests.
type Adapter struct{}

// New returns an Argo CD format adapter.
func New() *Adapter {
	return &Adapter{}
}

func (a *Adapter) Format() ir.Format { return ir.FormatArgo }

func (a *Adapter) DisplayName() string { return "Argo CD" }

func (a *Adapter) Description() string {
	return "Argo CD Application (v1alpha1) with structured helm.valuesObject, or ApplicationSet for multi-cluster targets"
}

type objectMeta struct {
	Name        string            `yaml:"name,omitempty"`
	Namespace   string            `yaml:"namespace,omitempty"`
	Labels      map[string]string `yaml:"labels,omitempty"`
	Annotations map[string]string `yaml:"annotations,omitempty"`
	Finalizers  []string          `yaml:"finalizers,omitempty"`
}

type applicationDoc struct {
	APIVersion string          `yaml:"apiVersion"`
	Kind       string          `yaml:"kind"`
	Metadata   objectMeta      `yaml:"metadata"`
	Spec       applicationSpec `yaml:"spec"`
}

type applicationSpec struct {
	Project           string             `yaml:"project"`
	Source            *sourceSpec        `yaml:"source,omitempty"`
	Sources           []sourceSpec       `yaml:"sources,omitempty"`
	Destination       destinationSpec    `yaml:"destination"`
	SyncPolicy        *syncPolicySpec    `yaml:"syncPolicy,omitempty"`
	IgnoreDifferences []ignoreDiffSpec   `yaml:"ignoreDifferences,omitempty"`
}

type sourceSpec struct {
	RepoURL        string         `yaml:"repoURL"`
	Chart          string         `yaml:"chart,omitempty"`
	Path           string         `yaml:"path,omitempty"`
	TargetRevision string         `yaml:"targetRevision,omitempty"`
	Ref            string         `yaml:"ref,omitempty"`
	Helm           *helmSpec      `yaml:"helm,omitempty"`
	Kustomize      *kustomizeSpec `yaml:"kustomize,omitempty"`
	Directory      *directorySpec `yaml:"directory,omitempty"`
}

type kustomizeSpec struct {
	NamePrefix        string            `yaml:"namePrefix,omitempty"`
	NameSuffix        string            `yaml:"nameSuffix,omitempty"`
	CommonLabels      map[string]string `yaml:"commonLabels,omitempty"`
	CommonAnnotations map[string]string `yaml:"commonAnnotations,omitempty"`
	Components        []string          `yaml:"components,omitempty"`
	Images            []string          `yaml:"images,omitempty"`
}

type directorySpec struct {
	Recurse bool   `yaml:"recurse,omitempty"`
	Include string `yaml:"include,omitempty"`
	Exclude string `yaml:"exclude,omitempty"`
}

type helmSpec struct {
	ReleaseName          string         `yaml:"releaseName,omitempty"`
	ValueFiles           []string       `yaml:"valueFiles,omitempty"`
	ValuesObject         map[string]any `yaml:"valuesObject,omitempty"`
	SkipCrds             bool           `yaml:"skipCrds,omitempty"`
	SkipSchemaValidation bool           `yaml:"skipSchemaValidation,omitempty"`
}

type destinationSpec struct {
	Server    string `yaml:"server,omitempty"`
	Name      string `yaml:"name,omitempty"`
	Namespace string `yaml:"namespace,omitempty"`
}

type syncPolicySpec struct {
	Automated   *automatedSync `yaml:"automated,omitempty"`
	SyncOptions []string       `yaml:"syncOptions,omitempty"`
	Retry       *retryPolicy   `yaml:"retry,omitempty"`
}

type automatedSync struct {
	Enabled  bool `yaml:"enabled,omitempty"`
	Prune    bool `yaml:"prune,omitempty"`
	SelfHeal bool `yaml:"selfHeal,omitempty"`
}

type retryPolicy struct {
	Limit int64 `yaml:"limit,omitempty"`
}

type ignoreDiffSpec struct {
	Group                 string   `yaml:"group,omitempty"`
	Kind                  string   `yaml:"kind"`
	Name                  string   `yaml:"name,omitempty"`
	Namespace             string   `yaml:"namespace,omitempty"`
	JSONPointers          []string `yaml:"jsonPointers,omitempty"`
	JQPathExpressions     []string `yaml:"jqPathExpressions,omitempty"`
	ManagedFieldsManagers []string `yaml:"managedFieldsManagers,omitempty"`
}

type applicationSetDoc struct {
	APIVersion string             `yaml:"apiVersion"`
	Kind       string             `yaml:"kind"`
	Metadata   objectMeta         `yaml:"metadata"`
	Spec       applicationSetSpec `yaml:"spec"`
}

type applicationSetSpec struct {
	Generators []appSetGenerator `yaml:"generators"`
	Template   appSetTemplate    `yaml:"template"`
}

type appSetGenerator struct {
	List *listGenerator `yaml:"list,omitempty"`
}

type listGenerator struct {
	Elements []map[string]any `yaml:"elements"`
}

type appSetTemplate struct {
	Metadata objectMeta      `yaml:"metadata"`
	Spec     applicationSpec `yaml:"spec"`
}

// Render generates Argo CD Application (or ApplicationSet when multiple targets are configured) YAML.
func (a *Adapter) Render(spec *ir.DeploymentSpec, opts ir.RenderOptions) (*ir.RenderResult, error) {
	res := &ir.RenderResult{Format: ir.FormatArgo}
	if err := spec.Validate(); err != nil {
		res.Diagnostics.Add(ir.SeverityError, "INVALID_SPEC", "", err.Error(), "")
		return res, err
	}
	if spec.Source.Kind == ir.SourceLocal {
		msg := fmt.Sprintf("Argo CD cannot deploy a local chart path (%q) without a remote Helm, OCI, or Git source", spec.Source.LocalPath)
		res.Diagnostics.Add(ir.SeverityError, "LOCAL_SOURCE_UNSUPPORTED", "source.localPath", msg, "Push the chart to an OCI/Helm registry or Git repository first.")
		return res, fmt.Errorf("%s", msg)
	}

	name := ir.ToDNS1123(spec.Name)
	controllerNS := spec.ControllerNamespace
	if controllerNS == "" {
		controllerNS = defaultNamespace
	}
	project := opts.ArgoProject
	if project == "" {
		project = defaultProject
	}

	values, err := spec.EffectiveValues()
	if err != nil {
		return nil, err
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

	primarySource, extraSources := buildSources(spec, opts, values, &res.Diagnostics)

	if spec.Source.AuthSecretRef != "" {
		res.Diagnostics.Add(ir.SeverityInfo, "AUTH_SECRET_REF", "source.authSecretRef",
			fmt.Sprintf("Ensure Argo CD repository Secret %q exists in namespace %q with matching url/credentials.", spec.Source.AuthSecretRef, controllerNS), "")
	}
	if len(spec.ValuesFrom) > 0 {
		res.Diagnostics.Add(ir.SeverityLossy, "ARGO_VALUES_FROM_UNSUPPORTED", "valuesFrom",
			fmt.Sprintf("Argo CD does not support referencing %d ConfigMap/Secret valuesFrom sources directly on Application.", len(spec.ValuesFrom)),
			"Use External Secrets / Argo CD Config Management Plugins or inline the values into valuesObject.")
	}
	if spec.EffectiveWorkloadKind() == ir.WorkloadHelm {
		if spec.Sync.Atomic {
			res.Diagnostics.Add(ir.SeverityWarning, "ARGO_ATOMIC_UNSUPPORTED", "sync.atomic",
				"Argo CD applies rendered Helm manifests directly rather than running `helm install --atomic`.", "")
		}
		if spec.Sync.DisableHooks {
			res.Diagnostics.Add(ir.SeverityWarning, "ARGO_DISABLE_HOOKS_PARTIAL", "sync.disableHooks",
				"Argo CD maps Helm hooks to Argo Sync hooks automatically; disabling Helm hooks has no direct flag on Application.spec.source.helm.", "")
		}
	}

	annotations := maps.Clone(spec.Annotations)
	if len(spec.DependsOn) > 0 {
		if annotations == nil {
			annotations = map[string]string{}
		}
		if _, exists := annotations["argocd.argoproj.io/sync-wave"]; !exists {
			annotations["argocd.argoproj.io/sync-wave"] = "1"
		}
		res.Diagnostics.Add(ir.SeverityWarning, "ARGO_DEPENDS_ON_SYNC_WAVE", "dependsOn",
			"Mapped dependsOn to argocd.argoproj.io/sync-wave annotation; sync waves order resources only within a parent App-of-Apps.",
			"Group dependent Applications under an Argo CD App-of-Apps or ApplicationSet.")
	}

	var finalizers []string
	if opts.ArgoIncludeFinalizer == nil || *opts.ArgoIncludeFinalizer {
		finalizers = []string{defaultFinalizer}
	}

	dest := destinationSpec{Namespace: spec.TargetNamespace}
	if spec.DestinationClusterName != "" {
		dest.Name = spec.DestinationClusterName
	} else if spec.DestinationServer != "" {
		dest.Server = spec.DestinationServer
	} else {
		dest.Server = defaultServer
	}

	appSpec := applicationSpec{
		Project:           project,
		Destination:       dest,
		SyncPolicy:        buildSyncPolicy(spec.Sync),
		IgnoreDifferences: buildIgnoreDiffs(spec.IgnoreDifferences),
	}
	if len(extraSources) > 0 {
		appSpec.Sources = append([]sourceSpec{primarySource}, extraSources...)
	} else {
		appSpec.Source = &primarySource
	}

	useAppSet := len(spec.Targets) > 0 && !(len(spec.Targets) == 1 && spec.Targets[0].MatchAll)
	if useAppSet {
		elements := make([]map[string]any, 0, len(spec.Targets))
		hasCustomValues := false
		for i, t := range spec.Targets {
			targetName := t.Name
			if targetName == "" {
				targetName = t.ClusterName
			}
			if targetName == "" {
				targetName = fmt.Sprintf("target-%d", i+1)
			}
			cluster := t.ClusterName
			if cluster == "" {
				cluster = targetName
			}
			ns := t.Namespace
			if ns == "" {
				ns = spec.TargetNamespace
			}
			elements = append(elements, map[string]any{
				"name":      ir.ToDNS1123(targetName),
				"cluster":   cluster,
				"namespace": ns,
			})
			if len(t.Values) > 0 {
				hasCustomValues = true
			}
		}
		if hasCustomValues {
			res.Diagnostics.Add(ir.SeverityWarning, "ARGO_TARGET_VALUES_PARTIAL", "targets[].values",
				"Per-target nested Helm values maps cannot be merged directly inside a basic ApplicationSet list generator.",
				"Move per-cluster values into Git valueFiles (e.g. values-{{name}}.yaml) referenced via multi-source ApplicationSet.")
		}

		tplSpec := appSpec
		tplSpec.Destination = destinationSpec{
			Name:      "{{cluster}}",
			Namespace: "{{namespace}}",
		}

		setDoc := applicationSetDoc{
			APIVersion: "argoproj.io/v1alpha1",
			Kind:       "ApplicationSet",
			Metadata: objectMeta{
				Name:      name,
				Namespace: controllerNS,
				Labels:    spec.Labels,
			},
			Spec: applicationSetSpec{
				Generators: []appSetGenerator{{
					List: &listGenerator{Elements: elements},
				}},
				Template: appSetTemplate{
					Metadata: objectMeta{
						Name:        "{{name}}-" + name,
						Namespace:   controllerNS,
						Labels:      spec.Labels,
						Annotations: annotations,
						Finalizers:  finalizers,
					},
					Spec: tplSpec,
				},
			},
		}

		yamlOut, err := yamlutil.MarshalDocument(setDoc)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:      "applicationset.yaml",
			Content:   yamlOut,
			SchemaKey: "argo_applicationset_v1alpha1",
		})
		resourcePaths = append(resourcePaths, "applicationset.yaml")
		res.Diagnostics.Add(ir.SeverityInfo, "ARGO_APPLICATIONSET_GENERATED", "targets",
			fmt.Sprintf("Generated ApplicationSet targeting %d environments via list generator.", len(spec.Targets)), "")
	} else {
		appDoc := applicationDoc{
			APIVersion: "argoproj.io/v1alpha1",
			Kind:       "Application",
			Metadata: objectMeta{
				Name:        name,
				Namespace:   controllerNS,
				Labels:      spec.Labels,
				Annotations: annotations,
				Finalizers:  finalizers,
			},
			Spec: appSpec,
		}
		yamlOut, err := yamlutil.MarshalDocument(appDoc)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:      "application.yaml",
			Content:   yamlOut,
			SchemaKey: "argo_application_v1alpha1",
		})
		resourcePaths = append(resourcePaths, "application.yaml")
	}

	if opts.ArgoIncludeRepoSecret {
		secretName := spec.Source.AuthSecretRef
		if secretName == "" {
			secretName = name + "-repo"
		}
		secData := map[string]string{
			"name": name,
		}
		switch spec.Source.Kind {
		case ir.SourceOCI:
			secData["type"] = "helm"
			secData["url"] = spec.Source.OCIRepoBase()
			secData["enableOCI"] = "true"
		case ir.SourceHelmRepo:
			secData["type"] = "helm"
			secData["url"] = spec.Source.RepoURL
		case ir.SourceGit:
			secData["type"] = "git"
			secData["url"] = spec.Source.RepoURL
		}
		secDoc := argoRepoSecretDoc{
			APIVersion: "v1",
			Kind:       "Secret",
			Metadata: objectMeta{
				Name:      secretName,
				Namespace: controllerNS,
				Labels: map[string]string{
					"argocd.argoproj.io/secret-type": "repository",
				},
			},
			Type:       "Opaque",
			StringData: secData,
		}
		secYAML, err := yamlutil.MarshalDocument(secDoc)
		if err != nil {
			return nil, err
		}
		files = append(files, ir.GeneratedFile{
			Path:    "repo-secret.yaml",
			Content: secYAML,
		})
		resourcePaths = append(resourcePaths, "repo-secret.yaml")
		res.Diagnostics.Add(ir.SeverityInfo, "ARGO_REPO_SECRET_EMITTED", "repo-secret.yaml",
			fmt.Sprintf("Emitted Argo CD repository Secret %q; add username/password via SOPS or ExternalSecrets if private.", secretName), "")
	}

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

type argoRepoSecretDoc struct {
	APIVersion string            `yaml:"apiVersion"`
	Kind       string            `yaml:"kind"`
	Metadata   objectMeta        `yaml:"metadata"`
	Type       string            `yaml:"type,omitempty"`
	StringData map[string]string `yaml:"stringData,omitempty"`
}

func buildSources(spec *ir.DeploymentSpec, opts ir.RenderOptions, values map[string]any, diags *ir.Diagnostics) (sourceSpec, []sourceSpec) {
	if spec.EffectiveWorkloadKind() != ir.WorkloadHelm {
		src := sourceSpec{}
		gitPath := strings.TrimSpace(spec.Source.GitPath)
		if gitPath == "" {
			gitPath = "."
		}
		switch spec.Source.Kind {
		case ir.SourceGit:
			src.RepoURL = spec.Source.RepoURL
			src.Path = gitPath
			src.TargetRevision = spec.Source.GitRef
			if src.TargetRevision == "" {
				src.TargetRevision = "HEAD"
			}
		case ir.SourceOCI:
			src.RepoURL = spec.Source.FullOCIURL()
			src.Path = gitPath
			src.TargetRevision = spec.Source.Version
			diags.Add(ir.SeverityWarning, "ARGO_OCI_NON_HELM_EXPERIMENTAL", "spec.source.repoURL",
				"Argo CD OCI support for non-Helm manifests relies on Argo CD v2.12+ OCI source features.",
				"Verify Argo CD OCI repository support or point to a Git repository instead.")
		}

		if spec.EffectiveWorkloadKind() == ir.WorkloadKustomize && spec.Kustomize != nil && !spec.Kustomize.IsEmpty() {
			var imgs []string
			for _, img := range spec.Kustomize.Images {
				if formatted := ir.FormatArgoImage(img); formatted != "" {
					imgs = append(imgs, formatted)
				}
			}
			src.Kustomize = &kustomizeSpec{
				NamePrefix:        spec.Kustomize.NamePrefix,
				NameSuffix:        spec.Kustomize.NameSuffix,
				CommonLabels:      spec.Kustomize.CommonLabels,
				CommonAnnotations: spec.Kustomize.CommonAnnotations,
				Components:        spec.Kustomize.Components,
				Images:            imgs,
			}
		}

		if spec.EffectiveWorkloadKind() == ir.WorkloadRawYAML && spec.RawYAML != nil {
			if spec.RawYAML.Recurse || spec.RawYAML.Include != "" || spec.RawYAML.Exclude != "" {
				src.Directory = &directorySpec{
					Recurse: spec.RawYAML.Recurse,
					Include: spec.RawYAML.Include,
					Exclude: spec.RawYAML.Exclude,
				}
			}
			if len(spec.RawYAML.Overlays) > 0 {
				diags.Add(ir.SeverityLossy, "ARGO_FLEET_YAML_OVERLAYS_UNSUPPORTED", "rawYaml.overlays",
					"Fleet raw-YAML overlays have no direct equivalent in Argo CD Application.spec.source.directory.",
					"Convert Fleet overlays into Kustomize overlays or Helm values files.")
			}
		}
		return src, nil
	}

	src := sourceSpec{}
	switch spec.Source.Kind {
	case ir.SourceHelmRepo:
		src.RepoURL = spec.Source.RepoURL
		src.Chart = spec.Source.Chart
		src.TargetRevision = spec.Source.Version
		if src.TargetRevision == "" {
			src.TargetRevision = "*"
			diags.Add(ir.SeverityInfo, "ARGO_HELM_DEFAULT_REVISION", "source.targetRevision",
				"Argo CD requires targetRevision for Helm charts; defaulted unpinned version to \"*\" (latest).",
				"Pin an explicit chart --version for deterministic GitOps upgrades.")
		}
	case ir.SourceOCI:
		src.RepoURL = spec.Source.OCIRepoBase()
		src.Chart = spec.Source.Chart
		src.TargetRevision = spec.Source.Version
		if src.TargetRevision == "" {
			src.TargetRevision = "*"
			diags.Add(ir.SeverityInfo, "ARGO_HELM_DEFAULT_REVISION", "source.targetRevision",
				"Argo CD requires targetRevision for Helm charts; defaulted unpinned version to \"*\" (latest).",
				"Pin an explicit chart --version for deterministic GitOps upgrades.")
		}
		diags.Add(ir.SeverityInfo, "ARGO_OCI_SCHEME_OMITTED", "source.repoURL",
			fmt.Sprintf("Argo CD uses repoURL %q without the oci:// prefix for OCI Helm registries.", src.RepoURL),
			"Ensure the OCI repository is configured in Argo CD with enableOCI: \"true\".")
	case ir.SourceGit:
		src.RepoURL = spec.Source.RepoURL
		src.Path = spec.Source.GitPath
		src.TargetRevision = spec.Source.GitRef
		if src.TargetRevision == "" {
			src.TargetRevision = "HEAD"
		}
	}

	var valueFiles []string
	var extra []sourceSpec
	if len(spec.ValuesFiles) > 0 {
		if opts.ArgoValuesGitRepo != "" {
			for _, vf := range spec.ValuesFiles {
				clean := strings.TrimPrefix(vf, "./")
				valueFiles = append(valueFiles, "$values/"+clean)
			}
			ref := opts.ArgoValuesGitRef
			if ref == "" {
				ref = "HEAD"
			}
			extra = append(extra, sourceSpec{
				RepoURL:        opts.ArgoValuesGitRepo,
				TargetRevision: ref,
				Ref:            "values",
			})
		} else {
			valueFiles = append(valueFiles, spec.ValuesFiles...)
			if spec.Source.Kind != ir.SourceGit {
				diags.Add(ir.SeverityWarning, "ARGO_EXTERNAL_VALUES_FILES", "valuesFiles",
					"External valuesFiles on Helm/OCI charts require multi-source ($values) in Argo CD.",
					"Provide --argo-values-repo to emit a multi-source Application with ref: values.")
			}
		}
	}

	helm := &helmSpec{
		ReleaseName:          spec.EffectiveReleaseName(),
		ValueFiles:           valueFiles,
		ValuesObject:         values,
		SkipCrds:             spec.Sync.CRDPolicy == ir.CRDPolicySkip,
		SkipSchemaValidation: spec.Sync.SkipSchemaValidation,
	}
	if helm.ReleaseName != "" || len(helm.ValueFiles) > 0 || len(helm.ValuesObject) > 0 || helm.SkipCrds || helm.SkipSchemaValidation {
		src.Helm = helm
	}

	return src, extra
}

func buildSyncPolicy(sync ir.SyncPolicy) *syncPolicySpec {
	sp := &syncPolicySpec{}
	if sync.Automated || sync.Prune || sync.SelfHeal {
		sp.Automated = &automatedSync{
			Enabled:  sync.Automated,
			Prune:    sync.Prune,
			SelfHeal: sync.SelfHeal,
		}
	}
	if sync.CreateNamespace {
		sp.SyncOptions = append(sp.SyncOptions, "CreateNamespace=true")
	}
	if sync.ServerSideApply {
		sp.SyncOptions = append(sp.SyncOptions, "ServerSideApply=true")
	}
	if sync.CRDPolicy == ir.CRDPolicyCreateReplace {
		sp.SyncOptions = append(sp.SyncOptions, "Replace=true")
	}
	if sync.Retries > 0 {
		sp.Retry = &retryPolicy{Limit: int64(sync.Retries)}
	}
	if sp.Automated == nil && len(sp.SyncOptions) == 0 && sp.Retry == nil {
		return nil
	}
	return sp
}

func buildIgnoreDiffs(rules []ir.IgnoreRule) []ignoreDiffSpec {
	if len(rules) == 0 {
		return nil
	}
	out := make([]ignoreDiffSpec, 0, len(rules))
	for _, r := range rules {
		if r.Kind == "" {
			continue
		}
		out = append(out, ignoreDiffSpec{
			Group:                 r.Group,
			Kind:                  r.Kind,
			Name:                  r.Name,
			Namespace:             r.Namespace,
			JSONPointers:          r.JSONPointers,
			JQPathExpressions:     r.JQPathExpressions,
			ManagedFieldsManagers: r.ManagedFieldsManagers,
		})
	}
	return out
}
