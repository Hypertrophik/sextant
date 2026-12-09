package cli

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"sextant/internal/export"
	"sextant/internal/formats"
	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/internal/validate"
)

type convertFlags struct {
	from                    string
	fromFormat              string
	to                      string
	controllerNamespace     string
	includeNamespace        bool
	includeKustomization    bool
	fluxLegacyOCI           bool
	fluxKustomization       bool
	fluxKustomizationPath   string
	fluxGitSource           string
	argoProject             string
	argoValuesRepo          string
	argoValuesRef           string
	argoRepoSecret          bool
	fleetGitRepo            bool
	fleetGitRepoURL         string
	fleetGitBranch          string
	fleetBundlePath         string
	fleetSeparateValues     bool
	fleetTarget             string
	gitRepo                 string
	gitRef                  string
	gitPath                 string
	registerParentKustomize bool
	outputDir               string
	overwrite               bool
	strict                  bool
}

func newConvertCmd() *cobra.Command {
	f := &convertFlags{}
	cmd := &cobra.Command{
		Use:   "convert",
		Short: "Translate existing Flux v2, Argo CD, or Rancher Fleet manifests into another GitOps format",
		Example: `  # Auto-detect Flux directory and translate to Argo CD
  sextant convert --from ./deploy/flux-app --to argocd -o ./deploy/argo-app

  # Convert Argo CD Application to Rancher Fleet HelmOp
  sextant convert --from ./application.yaml --to fleet-helmop --fleet-target all

  # Convert Rancher Fleet bundle to Flux v2
  sextant convert --from ./fleet-bundle/ --from-format fleet --to flux -o ./flux-bundle`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConvert(cmd, f)
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&f.from, "from", "", "Path to existing GitOps YAML file or directory (required)")
	flags.StringVar(&f.fromFormat, "from-format", "", "Force input format: flux, argocd, fleet, fleet-helmop (default: auto-detect)")
	flags.StringVar(&f.to, "to", "", "Target GitOps format: flux, argocd, fleet, fleet-helmop (required)")
	flags.StringVar(&f.controllerNamespace, "controller-namespace", "", "Override GitOps controller namespace on output")
	flags.BoolVar(&f.includeNamespace, "include-namespace", false, "Emit namespace.yaml when target namespace is set")
	flags.BoolVar(&f.includeKustomization, "include-kustomization", false, "Emit kustomization.yaml listing generated manifests")
	flags.BoolVar(&f.fluxLegacyOCI, "flux-legacy-oci", false, "Flux only: emit HelmRepository (type: oci) instead of OCIRepository + chartRef")
	flags.BoolVar(&f.fluxKustomization, "flux-kustomization", false, "Flux only: emit flux-kustomization.yaml")
	flags.StringVar(&f.fluxKustomizationPath, "flux-kustomization-path", "", "Flux Kustomization spec.path")
	flags.StringVar(&f.fluxGitSource, "flux-git-source", "flux-system", "Flux Kustomization GitRepository sourceRef name")
	flags.StringVar(&f.argoProject, "argo-project", "default", "Argo CD AppProject name")
	flags.StringVar(&f.argoValuesRepo, "argo-values-repo", "", "Argo CD multi-source Git repository URL for external values")
	flags.StringVar(&f.argoValuesRef, "argo-values-ref", "", "Git ref for --argo-values-repo")
	flags.BoolVar(&f.argoRepoSecret, "argo-repo-secret", false, "Argo CD only: emit repository Secret template")
	flags.BoolVar(&f.fleetGitRepo, "fleet-gitrepo", false, "Fleet only: emit parent gitrepo.yaml alongside fleet.yaml")
	flags.StringVar(&f.fleetGitRepoURL, "fleet-gitrepo-url", "", "Git repository URL for Fleet GitRepo")
	flags.StringVar(&f.fleetGitBranch, "fleet-git-branch", "", "Git branch for Fleet GitRepo")
	flags.StringVar(&f.fleetBundlePath, "fleet-bundle-path", ".", "Bundle path inside Git repository for Fleet GitRepo")
	flags.BoolVar(&f.fleetSeparateValues, "fleet-separate-values", false, "Fleet only: emit values into a separate values.yaml file")
	flags.StringVar(&f.fleetTarget, "fleet-target", "", "Override Fleet target selector: all, none, cluster:<name>, group:<name>, or label:k=v")
	flags.StringVar(&f.gitRepo, "git-repo", "", "Git repository URL when upgrading local Fleet bundles for Flux/Argo CD")
	flags.StringVar(&f.gitRef, "git-ref", "", "Git branch/tag override for converted Git sources")
	flags.StringVar(&f.gitPath, "git-path", "", "Git path override for converted sources")
	flags.BoolVar(&f.registerParentKustomize, "register-parent-kustomization", false, "Register exported directory in parent kustomization.yaml when using -o")
	flags.StringVarP(&f.outputDir, "output", "o", "", "Output directory to write converted manifests")
	flags.BoolVar(&f.overwrite, "overwrite", false, "Overwrite existing files in --output directory")
	flags.BoolVar(&f.strict, "strict", false, "Exit non-zero if any parse or render warning/lossy diagnostic is emitted")

	_ = cmd.MarkFlagRequired("from")
	_ = cmd.MarkFlagRequired("to")
	return cmd
}

func runConvert(cmd *cobra.Command, f *convertFlags) error {
	targetFormat, err := formats.ParseFormat(f.to)
	if err != nil {
		return err
	}

	var forcedFrom ir.Format
	if strings.TrimSpace(f.fromFormat) != "" {
		forcedFrom, err = formats.ParseFormat(f.fromFormat)
		if err != nil {
			return err
		}
	}

	inputFiles, err := formats.ReadInputFiles(f.from)
	if err != nil {
		return err
	}

	reg := formats.NewDefaultRegistry()
	parseRes, err := reg.ParseAuto(inputFiles, forcedFrom)
	if err != nil {
		return err
	}

	fmt.Fprintf(cmd.ErrOrStderr(), "Detected source format: %s (%d deployment(s))\n", parseRes.SourceFormat, len(parseRes.Specs))
	// Diagnostics quote fields from the input manifests, which may be third-party.
	for _, d := range parseRes.Diagnostics {
		fmt.Fprintln(cmd.ErrOrStderr(), sources.SanitizeTerminalText(d.String(), false))
	}
	if f.strict && parseRes.Diagnostics.HasWarnings() {
		return fmt.Errorf("strict mode failed due to parse warning/lossy diagnostics")
	}

	adapter, err := reg.Get(targetFormat)
	if err != nil {
		return err
	}

	var overrideTargets []ir.TargetOverride
	fleetDefaultAll := false
	if strings.TrimSpace(f.fleetTarget) != "" {
		if strings.EqualFold(strings.TrimSpace(f.fleetTarget), "all") {
			fleetDefaultAll = true
		} else {
			overrideTargets, err = ir.ParseFleetTarget(f.fleetTarget)
			if err != nil {
				return err
			}
		}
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
		FleetDefaultAllClusters:      fleetDefaultAll,
	}

	var allStreams []string
	for _, spec := range parseRes.Specs {
		if f.controllerNamespace != "" {
			spec.ControllerNamespace = f.controllerNamespace
		}
		if strings.TrimSpace(f.gitRepo) != "" {
			if spec.Source.Kind == ir.SourceLocal {
				gpath := strings.TrimSpace(f.gitPath)
				if gpath == "" {
					gpath = spec.Source.LocalPath
				}
				if gpath == "" {
					gpath = "."
				}
				spec.Source = ir.ChartSource{
					Kind:            ir.SourceGit,
					RepoURL:         strings.TrimSpace(f.gitRepo),
					GitRef:          strings.TrimSpace(f.gitRef),
					GitPath:         gpath,
					AuthSecretRef:   spec.Source.AuthSecretRef,
					InsecureSkipTLS: spec.Source.InsecureSkipTLS,
				}
			} else {
				spec.Source.RepoURL = strings.TrimSpace(f.gitRepo)
			}
		}
		if strings.TrimSpace(f.gitRef) != "" && spec.Source.Kind == ir.SourceGit {
			spec.Source.GitRef = strings.TrimSpace(f.gitRef)
		}
		if strings.TrimSpace(f.gitPath) != "" {
			spec.Source.GitPath = strings.TrimSpace(f.gitPath)
		}
		if len(overrideTargets) > 0 {
			spec.Targets = overrideTargets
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
			return fmt.Errorf("converted manifests for %q failed CRD schema validation (%d error(s))", spec.Name, len(valErrs))
		}
		if f.strict && res.Diagnostics.HasWarnings() {
			return fmt.Errorf("strict mode failed due to render warning/lossy diagnostics")
		}

		if f.outputDir != "" {
			destDir := f.outputDir
			if len(parseRes.Specs) > 1 {
				destDir = filepath.Join(f.outputDir, ir.ToDNS1123(spec.Name))
			}
			reports, err := export.WriteFiles(destDir, res.Files, f.overwrite)
			if err != nil {
				return err
			}
			for _, rep := range reports {
				fmt.Fprintf(cmd.ErrOrStderr(), "Wrote %s (%d bytes)\n", rep.Path, rep.Bytes)
			}
			if f.registerParentKustomize {
				if parentPath, found := export.FindParentKustomization(destDir); found {
					added, regErr := export.RegisterInParentKustomization(parentPath, filepath.Base(destDir))
					if regErr != nil {
						return regErr
					}
					if added {
						fmt.Fprintf(cmd.ErrOrStderr(), "Registered %s in %s\n", filepath.Base(destDir), parentPath)
					}
				}
			}
			continue
		}

		allStreams = append(allStreams, export.FormatMultiDoc(res.Files))
	}

	if f.outputDir == "" {
		fmt.Fprint(cmd.OutOrStdout(), strings.Join(allStreams, "---\n"))
	}
	return nil
}
