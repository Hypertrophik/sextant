package ir

// GeneratedFile represents one YAML output file emitted by a format renderer.
type GeneratedFile struct {
	Path      string `json:"path" yaml:"path"`
	Content   string `json:"content" yaml:"content"`
	SchemaKey string `json:"schemaKey,omitempty" yaml:"schemaKey,omitempty"`
}

// RenderResult bundles all emitted files and translation diagnostics for one target format.
type RenderResult struct {
	Format      Format          `json:"format" yaml:"format"`
	Files       []GeneratedFile `json:"files" yaml:"files"`
	Diagnostics Diagnostics     `json:"diagnostics,omitempty" yaml:"diagnostics,omitempty"`
}

// RenderOptions controls format-specific output choices during rendering.
type RenderOptions struct {
	IncludeNamespace             bool   `json:"includeNamespace,omitempty"`
	IncludeKustomization         bool   `json:"includeKustomization,omitempty"`
	FluxUseLegacyHelmRepo        bool   `json:"fluxUseLegacyHelmRepoOCI,omitempty"`
	FluxIncludeFluxKustomization bool   `json:"fluxIncludeFluxKustomization,omitempty"`
	FluxKustomizationPath        string `json:"fluxKustomizationPath,omitempty"`
	FluxGitSourceName            string `json:"fluxGitSourceName,omitempty"`
	ArgoProject                  string `json:"argoProject,omitempty"`
	ArgoIncludeFinalizer         *bool  `json:"argoIncludeFinalizer,omitempty"`
	ArgoValuesGitRepo            string `json:"argoValuesGitRepo,omitempty"`
	ArgoValuesGitRef             string `json:"argoValuesGitRef,omitempty"`
	ArgoIncludeRepoSecret        bool   `json:"argoIncludeRepoSecret,omitempty"`
	FleetIncludeGitRepo          bool   `json:"fleetIncludeGitRepo,omitempty"`
	FleetGitRepoURL              string `json:"fleetGitRepoUrl,omitempty"`
	FleetGitBranch               string `json:"fleetGitBranch,omitempty"`
	FleetBundlePath              string `json:"fleetBundlePath,omitempty"`
	FleetSeparateValuesFile      bool   `json:"fleetSeparateValuesFile,omitempty"`
	FleetDefaultAllClusters      bool   `json:"fleetDefaultAllClusters,omitempty"`
	// FleetDependsOnSelectors adds `dependsOn: [{selector: {matchLabels: ...}}]` entries to fleet.yaml / HelmOp,
	// one per map, so a bundle waits until every bundle carrying those labels is Ready on the same cluster.
	FleetDependsOnSelectors []map[string]string `json:"fleetDependsOnSelectors,omitempty"`
}
