package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"sextant/internal/arch"
	"sextant/internal/export"
	"sextant/internal/formats"
	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/internal/validate"
)

func newArchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "arch",
		Short: "Design, scaffold, visualize, and lint GitOps repository layouts",
	}
	cmd.AddCommand(
		newArchInitCmd(),
		newArchTreeCmd(),
		newArchLintCmd(),
	)
	return cmd
}

type archInitFlags struct {
	to                  string
	format              string
	topology            string
	name                string
	tiers               string
	envs                string
	gitRepo             string
	gitBranch           string
	controllerNamespace string
	fluxGitSource       string
	argoProject         string
	argoMatrixStrategy  string
	outputDir           string
	overwrite           bool
}

func newArchInitCmd() *cobra.Command {
	f := &archInitFlags{}
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Scaffold a tiered GitOps repository layout and .sextant.yaml blueprint",
		Example: `  # Multi-environment Flux v2 layout
  sextant arch init --to flux --topology environments -o ./my-fleet-repo

  # Argo CD ApplicationSet matrix layout
  sextant arch init --to argocd --topology fleet-matrix --envs dev,staging,prod -o ./argo-repo`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runArchInit(cmd, f)
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&f.to, "to", "flux", "Target GitOps format: flux, argocd, fleet, fleet-helmop")
	flags.StringVar(&f.format, "format", "", "Alias for --to")
	flags.StringVar(&f.topology, "topology", "environments", "Repository topology: single-tiered, environments, fleet-matrix (fleet-matrix only differs from environments for Argo CD, where it generates ApplicationSets)")
	flags.StringVar(&f.name, "name", "gitops-cluster", "Cluster/repository blueprint name")
	flags.StringVar(&f.tiers, "tiers", "crds,infrastructure,apps", "Comma-separated reconciliation tiers in dependency order")
	flags.StringVar(&f.envs, "envs", "dev,staging,prod", "Comma-separated environments/clusters")
	flags.StringVar(&f.gitRepo, "git-repo", "https://github.com/example/gitops-repo.git", "Git repository URL for Argo CD / Fleet bootstrap manifests")
	flags.StringVar(&f.gitBranch, "git-branch", "main", "Git branch tracked by bootstrap manifests")
	flags.StringVar(&f.controllerNamespace, "controller-namespace", "", "Override GitOps controller namespace")
	flags.StringVar(&f.fluxGitSource, "flux-git-source", "flux-system", "Flux GitRepository sourceRef name")
	flags.StringVar(&f.argoProject, "argo-project", "default", "Argo CD AppProject name")
	flags.StringVar(&f.argoMatrixStrategy, "argo-matrix-strategy", "rolling-sync", "Argo CD fleet-matrix tier ordering: rolling-sync (one ApplicationSet, Progressive Syncs) or per-tier (unordered)")
	flags.StringVarP(&f.outputDir, "output", "o", "", "Output directory to scaffold repository layout")
	flags.BoolVar(&f.overwrite, "overwrite", false, "Overwrite existing files in --output directory")
	return cmd
}

func runArchInit(cmd *cobra.Command, f *archInitFlags) error {
	rawFmt := f.to
	if cmd.Flags().Changed("format") && strings.TrimSpace(f.format) != "" {
		rawFmt = f.format
	}
	targetFormat, err := formats.ParseFormat(rawFmt)
	if err != nil {
		return err
	}
	topo, err := arch.ParseTopology(f.topology)
	if err != nil {
		return err
	}
	matrixStrategy, err := arch.ParseArgoMatrixStrategy(f.argoMatrixStrategy)
	if err != nil {
		return err
	}
	if targetFormat != ir.FormatArgo || topo != arch.TopologyFleetMatrix {
		matrixStrategy = "" // only meaningful for Argo CD fleet-matrix; keep other blueprints minimal
	}
	tiers, err := arch.ParseTiersCSV(f.tiers)
	if err != nil {
		return err
	}

	var envs []arch.EnvironmentSpec
	if cmd.Flags().Changed("envs") || topo != arch.TopologySingleTiered {
		envs, err = arch.ParseEnvironmentsCSV(f.envs)
		if err != nil {
			return err
		}
	} else {
		envs = arch.DefaultEnvironments(topo)
	}

	bp := &arch.Blueprint{
		Name:                f.name,
		Format:              targetFormat,
		Topology:            topo,
		GitRepoURL:          f.gitRepo,
		GitBranch:           f.gitBranch,
		ControllerNamespace: f.controllerNamespace,
		FluxGitSourceName:   f.fluxGitSource,
		ArgoProject:         f.argoProject,
		ArgoMatrixStrategy:  matrixStrategy,
		Tiers:               tiers,
		Environments:        envs,
	}

	res, err := arch.Scaffold(bp)
	if err != nil {
		return err
	}
	if valErrs := validate.Default().ValidateResult(res); len(valErrs) > 0 {
		for _, ve := range valErrs {
			fmt.Fprintln(cmd.ErrOrStderr(), "Schema validation error:", ve.String())
		}
		return fmt.Errorf("scaffolded manifests failed CRD schema validation (%d error(s))", len(valErrs))
	}
	printDiagnostics(cmd, res)

	if f.outputDir != "" {
		reports, err := export.WriteFiles(f.outputDir, res.Files, f.overwrite)
		if err != nil {
			return err
		}
		for _, rep := range reports {
			fmt.Fprintf(cmd.ErrOrStderr(), "Wrote %s (%d bytes)\n", rep.Path, rep.Bytes)
		}
		return nil
	}

	fmt.Fprint(cmd.OutOrStdout(), export.FormatMultiDoc(res.Files))
	return nil
}

// inspectRepoForCLI runs arch.InspectRepoWithOptions and points file-limit failures at --max-files.
func inspectRepoForCLI(args []string, maxFiles int) (*arch.RepoSummary, error) {
	dir := "."
	if len(args) > 0 {
		dir = args[0]
	}
	if maxFiles < 0 {
		return nil, fmt.Errorf("--max-files must not be negative")
	}
	opts := arch.InspectOptions{Limits: formats.InputLimits{MaxFiles: maxFiles}}
	summary, err := arch.InspectRepoWithOptions(dir, formats.NewDefaultRegistry(), opts)
	var tooMany *formats.TooManyFilesError
	if errors.As(err, &tooMany) {
		return nil, fmt.Errorf("%w; raise the limit with --max-files", err)
	}
	return summary, err
}

func addMaxFilesFlag(cmd *cobra.Command, maxFiles *int) {
	cmd.Flags().IntVar(maxFiles, "max-files", arch.DefaultInspectLimits.MaxFiles, "Maximum number of YAML files to scan")
}

func newArchTreeCmd() *cobra.Command {
	var maxFiles int
	cmd := &cobra.Command{
		Use:   "tree [dir]",
		Short: "Visualize a GitOps repository's tier DAG, workloads, and layout health",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			summary, err := inspectRepoForCLI(args, maxFiles)
			if err != nil {
				return err
			}
			fmt.Fprint(cmd.OutOrStdout(), sources.SanitizeTerminalText(arch.FormatTree(summary), true))
			return nil
		},
	}
	addMaxFilesFlag(cmd, &maxFiles)
	return cmd
}

func newArchLintCmd() *cobra.Command {
	var strict bool
	var maxFiles int
	cmd := &cobra.Command{
		Use:   "lint [dir]",
		Short: "Detect GitOps repository anti-patterns (flat sprawl, orphan dirs, missing tier order)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			summary, err := inspectRepoForCLI(args, maxFiles)
			if err != nil {
				return err
			}
			if len(summary.Findings) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "✓ No layout issues detected.")
				return nil
			}
			for _, f := range summary.Findings {
				fmt.Fprintln(cmd.OutOrStdout(), sources.SanitizeTerminalText(f.String(), false))
			}
			if summary.HasErrors() || (strict && summary.HasWarnings()) {
				return fmt.Errorf("repository layout lint found %d issue(s)", len(summary.Findings))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&strict, "strict", false, "Exit non-zero on warnings as well as errors")
	addMaxFilesFlag(cmd, &maxFiles)
	return cmd
}
