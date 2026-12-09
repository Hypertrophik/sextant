package cli

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"sextant/internal/arch"
	"sextant/internal/export"
	"sextant/internal/formats"
	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/internal/sources/artifacthub"
	"sextant/internal/sources/helmrepo"
	"sextant/internal/sources/oci"
	"sextant/internal/validate"
)

type generateFlags struct {
	to                       string
	workload                 string
	artifactHub              string
	name                     string
	releaseName              string
	namespace                string
	controllerNamespace      string
	repo                     string
	chart                    string
	version                  string
	gitRepo                  string
	gitRef                   string
	gitPath                  string
	kustomizeNamePrefix      string
	kustomizeNameSuffix      string
	kustomizeImages          []string
	kustomizeComponents      []string
	yamlRecurse              bool
	yamlInclude              string
	yamlExclude              string
	fleetYAMLOverlays        []string
	valuesFiles              []string
	setValues                []string
	valuesSchemaPath         string
	validateValues           bool
	preset                   string
	interval                 string
	authSecret               string
	insecureTLS              bool
	includeNamespace         bool
	includeKustomization     bool
	fluxLegacyOCI            bool
	fluxKustomization        bool
	fluxKustomizationPath    string
	fluxGitSource            string
	argoProject              string
	argoDestination          string
	argoValuesRepo           string
	argoValuesRef            string
	argoRepoSecret           bool
	fleetGitRepo             bool
	fleetGitRepoURL          string
	fleetGitBranch           string
	fleetBundlePath          string
	fleetSeparateValues      bool
	fleetTarget              string
	registerParentKustomize  bool
	tier                     string
	env                      string
	outputDir                string
	overwrite                bool
	strict                   bool
}

func newGenerateCmd() *cobra.Command {
	f := &generateFlags{}
	cmd := &cobra.Command{
		Use:   "generate",
		Short: "Generate GitOps manifests from Helm chart coordinates and values",
		Example: `  # Flux v2 from HTTP Helm repo
  sextant generate --to flux --repo https://kubernetes.github.io/ingress-nginx --chart ingress-nginx --version 4.12.0 -n ingress-nginx

  # Argo CD from OCI Helm chart
  sextant generate --to argocd --chart oci://ghcr.io/stefanprodan/charts/podinfo --version 6.17.0 -n podinfo

  # Rancher Fleet HelmOp from OCI Helm chart
  sextant generate --to fleet-helmop --chart oci://ghcr.io/stefanprodan/charts/podinfo --version 6.17.0 -n podinfo`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGenerate(cmd, f)
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&f.to, "to", "", "Target GitOps format: flux, argocd, fleet, fleet-helmop (required)")
	flags.StringVar(&f.workload, "workload", "helm", "Workload kind: helm, kustomize, or yaml")
	flags.StringVar(&f.artifactHub, "artifacthub", "", "Artifact Hub package ref (<repo>/<chart>) to resolve chart coordinates and schema")
	flags.StringVar(&f.name, "name", "", "Kubernetes resource name (defaults to chart name)")
	flags.StringVar(&f.releaseName, "release-name", "", "Helm release name (defaults to --name)")
	flags.StringVarP(&f.namespace, "namespace", "n", "", "Target Kubernetes namespace")
	flags.StringVar(&f.controllerNamespace, "controller-namespace", "", "GitOps controller namespace (e.g. flux-system, argocd, fleet-default)")
	flags.StringVar(&f.repo, "repo", "", "HTTP/S Helm chart repository URL")
	flags.StringVar(&f.chart, "chart", "", "Helm chart name or full oci:// registry reference")
	flags.StringVar(&f.version, "version", "", "Helm chart version or SemVer constraint")
	flags.StringVar(&f.gitRepo, "git-repo", "", "Git repository URL containing the chart")
	flags.StringVar(&f.gitRef, "git-ref", "", "Git branch or tag (refs/tags/...)")
	flags.StringVar(&f.gitPath, "git-path", "", "Path to the chart inside the Git repository")
	flags.StringVar(&f.kustomizeNamePrefix, "kustomize-name-prefix", "", "Kustomize: namePrefix applied to managed resources")
	flags.StringVar(&f.kustomizeNameSuffix, "kustomize-name-suffix", "", "Kustomize: nameSuffix applied to managed resources")
	flags.StringArrayVar(&f.kustomizeImages, "kustomize-image", nil, "Kustomize: image override ([old=]new[:tag|@digest], repeatable)")
	flags.StringArrayVar(&f.kustomizeComponents, "kustomize-component", nil, "Kustomize: relative component path (repeatable)")
	flags.BoolVar(&f.yamlRecurse, "yaml-recurse", false, "Raw YAML (Argo CD): recursively scan subdirectories")
	flags.StringVar(&f.yamlInclude, "yaml-include", "", "Raw YAML (Argo CD): glob pattern of files to include")
	flags.StringVar(&f.yamlExclude, "yaml-exclude", "", "Raw YAML (Argo CD): glob pattern of files to exclude")
	flags.StringArrayVar(&f.fleetYAMLOverlays, "fleet-yaml-overlay", nil, "Raw YAML (Fleet): overlays/<name> folder to enable (repeatable)")
	flags.StringArrayVarP(&f.valuesFiles, "values", "f", nil, "Values YAML file to merge (repeatable)")
	flags.StringArrayVar(&f.setValues, "set", nil, "Override value key=val (repeatable)")
	flags.StringVar(&f.valuesSchemaPath, "values-schema", "", "Path to local values.schema.json to validate values against")
	flags.BoolVar(&f.validateValues, "validate-values", false, "Validate merged values against the chart's values.schema.json")
	flags.StringVar(&f.preset, "preset", "production", "Sync policy preset: minimal or production")
	flags.StringVar(&f.interval, "interval", "", "Reconciliation interval override (e.g. 10m)")
	flags.StringVar(&f.authSecret, "auth-secret", "", "Kubernetes Secret name for repository/registry credentials")
	flags.BoolVar(&f.insecureTLS, "insecure", false, "Allow insecure TLS connections to registry/repo")
	flags.BoolVar(&f.includeNamespace, "include-namespace", false, "Emit namespace.yaml when --namespace is set")
	flags.BoolVar(&f.includeKustomization, "include-kustomization", false, "Emit kustomization.yaml listing generated manifests")
	flags.BoolVar(&f.fluxLegacyOCI, "flux-legacy-oci", false, "Flux only: emit HelmRepository (type: oci) instead of OCIRepository + chartRef")
	flags.BoolVar(&f.fluxKustomization, "flux-kustomization", false, "Flux only: emit flux-kustomization.yaml (kustomize.toolkit.fluxcd.io/v1)")
	flags.StringVar(&f.fluxKustomizationPath, "flux-kustomization-path", "", "Flux Kustomization spec.path (defaults to ./deploy/<name>)")
	flags.StringVar(&f.fluxGitSource, "flux-git-source", "flux-system", "Flux Kustomization GitRepository sourceRef name")
	flags.StringVar(&f.argoProject, "argo-project", "default", "Argo CD AppProject name")
	flags.StringVar(&f.argoDestination, "argo-destination", "", "Argo CD destination server URL or cluster name")
	flags.StringVar(&f.argoValuesRepo, "argo-values-repo", "", "Argo CD multi-source Git repository URL for external values")
	flags.StringVar(&f.argoValuesRef, "argo-values-ref", "", "Git ref for --argo-values-repo")
	flags.BoolVar(&f.argoRepoSecret, "argo-repo-secret", false, "Argo CD only: emit repository Secret template (enableOCI: true for OCI)")
	flags.BoolVar(&f.fleetGitRepo, "fleet-gitrepo", false, "Fleet only: emit parent gitrepo.yaml alongside fleet.yaml")
	flags.StringVar(&f.fleetGitRepoURL, "fleet-gitrepo-url", "", "Git repository URL for Fleet GitRepo")
	flags.StringVar(&f.fleetGitBranch, "fleet-git-branch", "", "Git branch for Fleet GitRepo")
	flags.StringVar(&f.fleetBundlePath, "fleet-bundle-path", ".", "Bundle path inside Git repository for Fleet GitRepo")
	flags.BoolVar(&f.fleetSeparateValues, "fleet-separate-values", false, "Fleet only: emit values into a separate values.yaml file")
	flags.StringVar(&f.fleetTarget, "fleet-target", "", "Fleet target selector: all, none, cluster:<name>, group:<name>, or label:k=v")
	flags.BoolVar(&f.registerParentKustomize, "register-parent-kustomization", false, "Register exported directory in parent kustomization.yaml when using -o")
	flags.StringVar(&f.tier, "tier", "", "Target repository tier when placing manifests into a .sextant.yaml repo")
	flags.StringVar(&f.env, "env", "", "Target environment overlay in a .sextant.yaml repo (default: all/base)")
	flags.StringVarP(&f.outputDir, "output", "o", "", "Output directory to write generated manifests")
	flags.BoolVar(&f.overwrite, "overwrite", false, "Overwrite existing files in --output directory")
	flags.BoolVar(&f.strict, "strict", false, "Exit non-zero if any warning or lossy diagnostic is emitted")

	_ = cmd.MarkFlagRequired("to")
	return cmd
}

func runGenerate(cmd *cobra.Command, f *generateFlags) error {
	targetFormat, err := formats.ParseFormat(f.to)
	if err != nil {
		return err
	}
	workloadKind, err := ir.ParseWorkloadKind(f.workload)
	if err != nil {
		return err
	}

	var (
		source       ir.ChartSource
		inferredName string
		resolvedMeta *sources.ChartMetadata
	)
	if workloadKind != ir.WorkloadHelm {
		if f.artifactHub != "" {
			return fmt.Errorf("--artifacthub is only supported for Helm chart workloads")
		}
		if f.repo != "" && !strings.HasPrefix(strings.TrimSpace(f.repo), "oci://") {
			return fmt.Errorf("--repo is only supported for Helm chart workloads (use --git-repo or --chart oci://...)")
		}
		if f.gitRepo != "" && f.gitPath == "" {
			f.gitPath = "."
		}
	}

	if f.artifactHub != "" {
		if f.repo != "" || f.chart != "" || f.gitRepo != "" {
			return fmt.Errorf("--artifacthub cannot be combined with --repo, --chart, or --git-repo")
		}
		parts := strings.Split(strings.TrimSpace(f.artifactHub), "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return fmt.Errorf("--artifacthub must be in <repo>/<chart> format (got %q)", f.artifactHub)
		}
		resolvedMeta, err = artifacthub.NewClient().LoadFullChart(cmd.Context(), parts[0], parts[1], f.version)
		if err != nil {
			return err
		}
		source = resolvedMeta.Source
		source.AuthSecretRef = f.authSecret
		source.InsecureSkipTLS = f.insecureTLS
		inferredName = resolvedMeta.NormalizedName
		if inferredName == "" {
			inferredName = resolvedMeta.Name
		}
	} else {
		source, inferredName, err = buildChartSource(f)
		if err != nil {
			return err
		}
	}

	name := strings.TrimSpace(f.name)
	if name == "" {
		name = ir.ToDNS1123(inferredName)
	} else {
		name = ir.ToDNS1123(name)
	}

	var syncPolicy ir.SyncPolicy
	switch strings.ToLower(strings.TrimSpace(f.preset)) {
	case "minimal":
		syncPolicy = ir.MinimalSyncPolicy()
	case "production", "":
		syncPolicy = ir.ProductionSyncPolicy()
	default:
		return fmt.Errorf("unsupported --preset %q (expected minimal or production)", f.preset)
	}
	if f.interval != "" {
		syncPolicy.Interval = f.interval
	}

	var mergedValues map[string]any
	if workloadKind == ir.WorkloadHelm || len(f.valuesFiles) > 0 || len(f.setValues) > 0 {
		mergedValues, err = loadMergedValues(f.valuesFiles, f.setValues)
		if err != nil {
			return err
		}
	}

	if workloadKind == ir.WorkloadHelm && (f.validateValues || f.valuesSchemaPath != "") {
		if err := validateChartValues(cmd, f, source, resolvedMeta, mergedValues); err != nil {
			return err
		}
	}

	targets, err := ir.ParseFleetTarget(f.fleetTarget)
	if err != nil {
		return err
	}

	var destServer, destCluster string
	if dest := strings.TrimSpace(f.argoDestination); dest != "" {
		if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") {
			destServer = dest
		} else {
			destCluster = dest
		}
	}

	var kustomizeOpts *ir.KustomizeOptions
	if workloadKind == ir.WorkloadKustomize {
		ko := ir.KustomizeOptions{
			NamePrefix: f.kustomizeNamePrefix,
			NameSuffix: f.kustomizeNameSuffix,
			Components: f.kustomizeComponents,
		}
		for _, rawImg := range f.kustomizeImages {
			if parsed := ir.ParseArgoImage(rawImg); parsed.Name != "" {
				ko.Images = append(ko.Images, parsed)
			}
		}
		if !ko.IsEmpty() {
			kustomizeOpts = &ko
		}
	}

	var rawYAMLOpts *ir.RawYAMLOptions
	if workloadKind == ir.WorkloadRawYAML {
		ro := ir.RawYAMLOptions{
			Recurse:  f.yamlRecurse,
			Include:  f.yamlInclude,
			Exclude:  f.yamlExclude,
			Overlays: f.fleetYAMLOverlays,
		}
		if !ro.IsEmpty() {
			rawYAMLOpts = &ro
		}
	}

	spec := &ir.DeploymentSpec{
		Name:                   name,
		ReleaseName:            f.releaseName,
		WorkloadKind:           workloadKind,
		TargetNamespace:        f.namespace,
		ControllerNamespace:    f.controllerNamespace,
		Source:                 source,
		Kustomize:              kustomizeOpts,
		RawYAML:                rawYAMLOpts,
		Values:                 mergedValues,
		Sync:                   syncPolicy,
		DestinationServer:      destServer,
		DestinationClusterName: destCluster,
		Targets:                targets,
	}

	opts := ir.RenderOptions{
		IncludeNamespace:             f.includeNamespace,
		IncludeKustomization:         f.includeKustomization,
		FluxUseLegacyHelmRepo:        f.fluxLegacyOCI,
		FluxIncludeFluxKustomization: f.fluxKustomization,
		FluxKustomizationPath:        f.fluxKustomizationPath,
		FluxGitSourceName:            f.fluxGitSource,
		ArgoProject:                  f.argoProject,
		ArgoValuesGitRepo:            f.argoValuesRepo,
		ArgoValuesGitRef:             f.argoValuesRef,
		ArgoIncludeRepoSecret:        f.argoRepoSecret,
		FleetIncludeGitRepo:          f.fleetGitRepo,
		FleetGitRepoURL:              f.fleetGitRepoURL,
		FleetGitBranch:               f.fleetGitBranch,
		FleetBundlePath:              f.fleetBundlePath,
		FleetSeparateValuesFile:      f.fleetSeparateValues,
	}

	reg := formats.NewDefaultRegistry()
	if strings.TrimSpace(f.tier) != "" || strings.TrimSpace(f.env) != "" {
		searchStart := f.outputDir
		if strings.TrimSpace(searchStart) == "" {
			searchStart = "."
		}
		repoRoot, bp, err := arch.LocateBlueprint(searchStart)
		if errors.Is(err, arch.ErrBlueprintNotFound) {
			return fmt.Errorf("no %s blueprint found at or above %s (run 'sextant arch init' first)", arch.BlueprintFileName, searchStart)
		}
		if err != nil {
			return err
		}
		if targetFormat != bp.Format {
			return fmt.Errorf("blueprint at %s uses format %q, which conflicts with --to %q", repoRoot, bp.Format, targetFormat)
		}
		plan, res, err := arch.PlanPlacement(bp, reg, spec, arch.PlacementOptions{
			Tier:        f.tier,
			Environment: f.env,
			RenderOpts:  opts,
		})
		printDiagnostics(cmd, res)
		if err != nil {
			return err
		}
		if valErrs := validate.Default().ValidateResult(res); len(valErrs) > 0 {
			for _, ve := range valErrs {
				fmt.Fprintln(cmd.ErrOrStderr(), "Schema validation error:", ve.String())
			}
			return fmt.Errorf("generated manifests failed CRD schema validation (%d error(s))", len(valErrs))
		}
		if f.strict && res.Diagnostics.HasWarnings() {
			return fmt.Errorf("strict mode failed due to warning/lossy diagnostics")
		}
		if f.outputDir != "" {
			reports, updatedKust, err := arch.ExecutePlacement(repoRoot, plan, f.overwrite)
			if err != nil {
				return err
			}
			for _, rep := range reports {
				fmt.Fprintf(cmd.ErrOrStderr(), "Wrote %s (%d bytes)\n", rep.Path, rep.Bytes)
			}
			for _, k := range updatedKust {
				fmt.Fprintf(cmd.ErrOrStderr(), "Registered in %s\n", k)
			}
			return nil
		}
		fmt.Fprint(cmd.OutOrStdout(), export.FormatMultiDoc(plan.Files))
		return nil
	}

	adapter, err := reg.Get(targetFormat)
	if err != nil {
		return err
	}

	res, err := adapter.Render(spec, opts)
	printDiagnostics(cmd, res)
	if err != nil {
		return err
	}

	if valErrs := validate.Default().ValidateResult(res); len(valErrs) > 0 {
		for _, ve := range valErrs {
			fmt.Fprintln(cmd.ErrOrStderr(), "Schema validation error:", ve.String())
		}
		return fmt.Errorf("generated manifests failed CRD schema validation (%d error(s))", len(valErrs))
	}

	if f.strict && res.Diagnostics.HasWarnings() {
		return fmt.Errorf("strict mode failed due to warning/lossy diagnostics")
	}

	if f.outputDir != "" {
		reports, err := export.WriteFiles(f.outputDir, res.Files, f.overwrite)
		if err != nil {
			return err
		}
		for _, rep := range reports {
			fmt.Fprintf(cmd.ErrOrStderr(), "Wrote %s (%d bytes)\n", rep.Path, rep.Bytes)
		}
		if f.registerParentKustomize {
			if parentPath, found := export.FindParentKustomization(f.outputDir); found {
				added, regErr := export.RegisterInParentKustomization(parentPath, filepath.Base(f.outputDir))
				if regErr != nil {
					return regErr
				}
				if added {
					fmt.Fprintf(cmd.ErrOrStderr(), "Registered %s in %s\n", filepath.Base(f.outputDir), parentPath)
				}
			}
		}
		return nil
	}

	fmt.Fprint(cmd.OutOrStdout(), export.FormatMultiDoc(res.Files))
	return nil
}

func buildChartSource(f *generateFlags) (ir.ChartSource, string, error) {
	if f.gitRepo != "" {
		if f.gitPath == "" {
			return ir.ChartSource{}, "", fmt.Errorf("--git-path is required when --git-repo is set")
		}
		base := path.Base(strings.TrimSuffix(f.gitPath, "/"))
		if base == "." || base == "/" || base == "" {
			base = path.Base(strings.TrimSuffix(f.gitRepo, ".git"))
		}
		return ir.ChartSource{
			Kind:            ir.SourceGit,
			RepoURL:         f.gitRepo,
			GitRef:          f.gitRef,
			GitPath:         f.gitPath,
			AuthSecretRef:   f.authSecret,
			InsecureSkipTLS: f.insecureTLS,
		}, base, nil
	}

	if strings.HasPrefix(strings.TrimSpace(f.chart), "oci://") {
		registry, repoPath, chart, err := ir.ParseOCIReference(f.chart)
		if err != nil {
			return ir.ChartSource{}, "", err
		}
		return ir.ChartSource{
			Kind:            ir.SourceOCI,
			Registry:        registry,
			RepositoryPath:  repoPath,
			Chart:           chart,
			Version:         f.version,
			AuthSecretRef:   f.authSecret,
			InsecureSkipTLS: f.insecureTLS,
		}, chart, nil
	}

	if f.repo == "" || f.chart == "" {
		return ir.ChartSource{}, "", fmt.Errorf("specify either (--repo and --chart), --chart oci://..., or (--git-repo and --git-path)")
	}

	if strings.HasPrefix(strings.TrimSpace(f.repo), "oci://") {
		combined := strings.TrimRight(strings.TrimSpace(f.repo), "/") + "/" + strings.TrimLeft(strings.TrimSpace(f.chart), "/")
		registry, repoPath, chart, err := ir.ParseOCIReference(combined)
		if err != nil {
			return ir.ChartSource{}, "", err
		}
		return ir.ChartSource{
			Kind:            ir.SourceOCI,
			Registry:        registry,
			RepositoryPath:  repoPath,
			Chart:           chart,
			Version:         f.version,
			AuthSecretRef:   f.authSecret,
			InsecureSkipTLS: f.insecureTLS,
		}, chart, nil
	}

	return ir.ChartSource{
		Kind:            ir.SourceHelmRepo,
		RepoURL:         f.repo,
		Chart:           f.chart,
		Version:         f.version,
		AuthSecretRef:   f.authSecret,
		InsecureSkipTLS: f.insecureTLS,
	}, f.chart, nil
}

func loadMergedValues(files []string, setOverrides []string) (map[string]any, error) {
	merged := map[string]any{}
	for _, p := range files {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read values file %s: %w", p, err)
		}
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse values file %s: %w", p, err)
		}
		if doc != nil {
			merged = ir.DeepMergeMaps(merged, doc)
		}
	}
	for _, kv := range setOverrides {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("invalid --set expression %q (expected key=value)", kv)
		}
		ir.SetNestedValue(merged, k, v)
	}
	if len(merged) == 0 {
		return nil, nil
	}
	return merged, nil
}

func printDiagnostics(cmd *cobra.Command, res *ir.RenderResult) {
	if res == nil || len(res.Diagnostics) == 0 {
		return
	}
	for _, d := range res.Diagnostics {
		fmt.Fprintln(cmd.ErrOrStderr(), sources.SanitizeTerminalText(d.String(), false))
	}
}

func validateChartValues(cmd *cobra.Command, f *generateFlags, source ir.ChartSource, meta *sources.ChartMetadata, overrides map[string]any) error {
	var schemaJSON, defaultValuesYAML string

	if f.valuesSchemaPath != "" {
		raw, err := os.ReadFile(f.valuesSchemaPath)
		if err != nil {
			return fmt.Errorf("read --values-schema %s: %w", f.valuesSchemaPath, err)
		}
		schemaJSON = string(raw)
	} else {
		if meta == nil {
			var err error
			switch source.Kind {
			case ir.SourceHelmRepo:
				meta, err = helmrepo.NewClient().LoadChart(cmd.Context(), source.RepoURL, source.Chart, source.Version)
			case ir.SourceOCI:
				meta, err = oci.NewClient(source.InsecureSkipTLS).LoadChart(cmd.Context(), source.FullOCIURL(), source.Version)
			}
			if err != nil {
				return fmt.Errorf("fetch chart values.schema.json: %w", err)
			}
		}
		if meta != nil {
			schemaJSON = meta.ValuesSchemaJSON
			defaultValuesYAML = meta.DefaultValuesYAML
		}
	}

	if strings.TrimSpace(schemaJSON) == "" {
		fmt.Fprintln(cmd.ErrOrStderr(), "[info] VALUES_SCHEMA_ABSENT: chart does not publish a values.schema.json; skipped values validation.")
		return nil
	}

	errs := validate.ValidateEffectiveValues(defaultValuesYAML, overrides, schemaJSON)
	if len(errs) > 0 {
		for _, ve := range errs {
			fmt.Fprintln(cmd.ErrOrStderr(), "Values schema error:", ve.String())
		}
		return fmt.Errorf("values failed chart values.schema.json validation (%d error(s))", len(errs))
	}
	return nil
}
