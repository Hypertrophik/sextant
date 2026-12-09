package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"sextant/internal/formats"
	"sextant/internal/helmtemplate"
	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/internal/sources/artifacthub"
	"sextant/internal/sources/helmrepo"
	"sextant/internal/sources/local"
	"sextant/internal/sources/oci"
)

type templateFlags struct {
	localPath   string
	repo        string
	chart       string
	version     string
	artifactHub string
	fromPath    string
	fromFormat  string
	name        string
	namespace   string
	valuesFiles []string
	setValues   []string
	includeCRDs bool
	kubeVersion string
	showNotes   bool
	insecureTLS bool
}

func newTemplateCmd() *cobra.Command {
	f := &templateFlags{}
	cmd := &cobra.Command{
		Use:   "template",
		Short: "Render Helm chart templates into Kubernetes YAML manifests offline (pure Go)",
		Example: `  # Render a local chart directory with value overrides
  sextant template --local ./my-chart --set replicaCount=3 -n apps --include-crds

  # Render directly from an Artifact Hub chart or OCI registry
  sextant template --chart oci://ghcr.io/stefanprodan/charts/podinfo --version 6.17.0

  # Render the Kubernetes manifests produced by an existing Flux/Argo/Fleet Helm deployment
  sextant template --from ./deploy/podinfo-flux`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTemplate(cmd, f)
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&f.localPath, "local", "", "Path to a local Helm chart directory or .tgz archive")
	flags.StringVar(&f.repo, "repo", "", "HTTP/S Helm chart repository URL")
	flags.StringVar(&f.chart, "chart", "", "Helm chart name or full oci:// registry reference")
	flags.StringVar(&f.version, "version", "", "Helm chart version or OCI tag")
	flags.StringVar(&f.artifactHub, "artifacthub", "", "Artifact Hub package ref (<repo>/<chart>)")
	flags.StringVar(&f.fromPath, "from", "", "Existing Flux, Argo CD, or Fleet manifest file/directory to template")
	flags.StringVar(&f.fromFormat, "from-format", "", "Force input format when using --from")
	flags.StringVar(&f.name, "name", "", "Helm release name (defaults to chart name)")
	flags.StringVarP(&f.namespace, "namespace", "n", "", "Target Kubernetes namespace")
	flags.StringArrayVarP(&f.valuesFiles, "values", "f", nil, "Values YAML file to merge (repeatable)")
	flags.StringArrayVar(&f.setValues, "set", nil, "Override value key=val (repeatable)")
	flags.BoolVar(&f.includeCRDs, "include-crds", false, "Include CRD manifests from chart crds/ directory")
	flags.StringVar(&f.kubeVersion, "kube-version", "", "Kubernetes version for .Capabilities.KubeVersion (e.g. 1.31.0)")
	flags.BoolVar(&f.showNotes, "show-notes", false, "Print rendered chart NOTES.txt to stderr")
	flags.BoolVar(&f.insecureTLS, "insecure", false, "Allow insecure TLS connections when fetching OCI/HTTP charts")

	return cmd
}

func runTemplate(cmd *cobra.Command, f *templateFlags) error {
	modeCount := 0
	if f.localPath != "" {
		modeCount++
	}
	if f.fromPath != "" {
		modeCount++
	}
	if f.artifactHub != "" {
		modeCount++
	}
	if f.repo != "" || f.chart != "" {
		modeCount++
	}
	if modeCount == 0 {
		return fmt.Errorf("specify --local, --from, --artifacthub, --chart oci://..., or (--repo and --chart)")
	}
	if modeCount > 1 {
		return fmt.Errorf("specify only one chart source (--local, --from, --artifacthub, or --repo/--chart)")
	}

	var (
		src          ir.ChartSource
		baseValues   map[string]any
		inferredName string
		inferredNS   string
	)

	switch {
	case f.localPath != "":
		meta, err := local.Load(f.localPath)
		if err != nil {
			return err
		}
		src = meta.Source
		inferredName = meta.NormalizedName

	case f.fromPath != "":
		var forced ir.Format
		var err error
		if strings.TrimSpace(f.fromFormat) != "" {
			forced, err = formats.ParseFormat(f.fromFormat)
			if err != nil {
				return err
			}
		}
		inputFiles, err := formats.ReadInputFiles(f.fromPath)
		if err != nil {
			return err
		}
		parsed, err := formats.NewDefaultRegistry().ParseAuto(inputFiles, forced)
		if err != nil {
			return err
		}
		var target *ir.DeploymentSpec
		for _, s := range parsed.Specs {
			if s.EffectiveWorkloadKind() == ir.WorkloadHelm {
				target = s
				break
			}
		}
		if target == nil {
			return fmt.Errorf("no Helm workload found in %s (detected %s)", f.fromPath, parsed.Specs[0].EffectiveWorkloadKind())
		}
		src = target.Source
		// The manifest's insecure/insecureSkipTLSVerify setting is meant for the in-cluster
		// controller. It must not silently downgrade this tool's own fetch to plain HTTP;
		// only the explicit --insecure flag can do that.
		if src.InsecureSkipTLS && !f.insecureTLS {
			fmt.Fprintln(cmd.ErrOrStderr(), "Note: manifest marks the chart source insecure; fetching over TLS anyway (pass --insecure to allow plain HTTP)")
		}
		src.InsecureSkipTLS = f.insecureTLS
		if src.Kind == ir.SourceLocal {
			src.LocalPath, err = formats.ResolveManifestLocalPath(f.fromPath, src.LocalPath)
			if err != nil {
				return err
			}
		}
		inferredName = target.EffectiveReleaseName()
		inferredNS = target.TargetNamespace
		baseValues, err = target.EffectiveValues()
		if err != nil {
			return err
		}

	case f.artifactHub != "":
		parts := strings.Split(strings.TrimSpace(f.artifactHub), "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return fmt.Errorf("--artifacthub must be in <repo>/<chart> format (got %q)", f.artifactHub)
		}
		meta, err := artifacthub.NewClient().LoadFullChart(cmd.Context(), parts[0], parts[1], f.version)
		if err != nil {
			return err
		}
		src = meta.Source
		src.InsecureSkipTLS = f.insecureTLS
		inferredName = meta.NormalizedName
		if inferredName == "" {
			inferredName = meta.Name
		}

	default:
		var err error
		src, inferredName, err = buildChartSource(&generateFlags{
			repo:        f.repo,
			chart:       f.chart,
			version:     f.version,
			insecureTLS: f.insecureTLS,
		})
		if err != nil {
			return err
		}
	}

	cliValues, err := loadMergedValues(f.valuesFiles, f.setValues)
	if err != nil {
		return err
	}
	mergedValues := baseValues
	if len(cliValues) > 0 {
		mergedValues = ir.DeepMergeMaps(mergedValues, cliValues)
	}

	relName := strings.TrimSpace(f.name)
	if relName == "" {
		relName = ir.ToDNS1123(inferredName)
	}
	ns := strings.TrimSpace(f.namespace)
	if ns == "" {
		ns = inferredNS
	}

	renderer := helmtemplate.NewRenderer(helmrepo.NewClient(), oci.NewClient(f.insecureTLS))
	res, err := renderer.Render(cmd.Context(), helmtemplate.Request{
		ReleaseName: relName,
		Namespace:   ns,
		Source:      src,
		Values:      mergedValues,
		IncludeCRDs: f.includeCRDs,
		KubeVersion: f.kubeVersion,
	})
	if err != nil {
		return err
	}

	fmt.Fprint(cmd.OutOrStdout(), helmtemplate.FormatCombinedYAML(res))
	if f.showNotes && res.Notes != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "\n---\n# NOTES:\n%s\n", sources.SanitizeTerminalText(res.Notes, true))
	}
	return nil
}
