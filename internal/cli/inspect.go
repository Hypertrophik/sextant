package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/internal/sources/artifacthub"
	"sextant/internal/sources/helmrepo"
	"sextant/internal/sources/local"
	"sextant/internal/sources/oci"
)

type inspectFlags struct {
	repo       string
	chart      string
	version    string
	showValues bool
	showSchema bool
	asJSON     bool
	insecure   bool
}

func newInspectCmd() *cobra.Command {
	f := &inspectFlags{}
	cmd := &cobra.Command{
		Use:   "inspect [target]",
		Short: "Inspect Helm chart metadata, versions, default values, and schema",
		Args:  cobra.MaximumNArgs(1),
		Example: `  # Inspect from Artifact Hub
  sextant inspect podinfo/podinfo

  # Inspect from an OCI registry
  sextant inspect oci://ghcr.io/stefanprodan/charts/podinfo --version 6.17.0

  # Inspect from an HTTP Helm repo
  sextant inspect --repo https://stefanprodan.github.io/podinfo --chart podinfo --version 6.17.0

  # Inspect a local chart directory or .tgz archive
  sextant inspect ./my-chart`,
		RunE: func(cmd *cobra.Command, args []string) error {
			target := ""
			if len(args) == 1 {
				target = strings.TrimSpace(args[0])
			}

			meta, err := resolveChartTarget(cmd, target, f)
			if err != nil {
				return err
			}

			if f.asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(meta)
			}

			if f.showValues {
				if meta.DefaultValuesYAML == "" {
					fmt.Fprintln(cmd.OutOrStdout(), "# No default values.yaml found for this chart.")
				} else {
					fmt.Fprint(cmd.OutOrStdout(), ensureTrailingNewline(meta.DefaultValuesYAML))
				}
				return nil
			}

			if f.showSchema {
				if meta.ValuesSchemaJSON == "" {
					fmt.Fprintln(cmd.OutOrStdout(), "{}")
				} else {
					fmt.Fprint(cmd.OutOrStdout(), ensureTrailingNewline(meta.ValuesSchemaJSON))
				}
				return nil
			}

			printChartSummary(cmd, meta)
			return nil
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&f.repo, "repo", "", "HTTP/S Helm repository URL")
	flags.StringVar(&f.chart, "chart", "", "Chart name (used with --repo)")
	flags.StringVar(&f.version, "version", "", "Specific chart version to inspect")
	flags.BoolVar(&f.showValues, "show-values", false, "Print the chart's default values.yaml")
	flags.BoolVar(&f.showSchema, "show-schema", false, "Print the chart's values.schema.json")
	flags.BoolVar(&f.asJSON, "json", false, "Output raw ChartMetadata JSON")
	flags.BoolVar(&f.insecure, "insecure", false, "Use plain HTTP for OCI registries")
	return cmd
}

func resolveChartTarget(cmd *cobra.Command, target string, f *inspectFlags) (*sources.ChartMetadata, error) {
	ctx := cmd.Context()

	if f.repo == "" && strings.HasPrefix(f.chart, "oci://") {
		return oci.NewClient(f.insecure).LoadChart(ctx, f.chart, f.version)
	}

	if f.repo != "" || f.chart != "" {
		repoURL := f.repo
		if repoURL == "" && (strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")) {
			repoURL = target
		}
		if repoURL == "" || f.chart == "" {
			return nil, fmt.Errorf("both --repo and --chart are required for HTTP Helm repository inspection")
		}
		return helmrepo.NewClient().LoadChart(ctx, repoURL, f.chart, f.version)
	}

	if target == "" {
		return nil, fmt.Errorf("provide an Artifact Hub ref (<repo>/<chart>), oci:// URL, local path, or --repo/--chart")
	}

	if strings.HasPrefix(target, "oci://") {
		return oci.NewClient(f.insecure).LoadChart(ctx, target, f.version)
	}

	if _, err := os.Stat(target); err == nil {
		return local.Load(target)
	}

	parts := strings.Split(target, "/")
	if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		return artifacthub.NewClient().LoadFullChart(ctx, parts[0], parts[1], f.version)
	}

	return nil, fmt.Errorf("unrecognized inspect target %q (expected <repo>/<chart>, oci://..., local path, or --repo/--chart)", target)
}

func printChartSummary(cmd *cobra.Command, meta *sources.ChartMetadata) {
	out := cmd.OutOrStdout()
	clean := func(s string) string {
		return sources.SanitizeTerminalText(s, false)
	}
	fmt.Fprintf(out, "Name:            %s\n", clean(meta.Name))
	fmt.Fprintf(out, "Version:         %s\n", dashIfEmpty(clean(meta.Version)))
	if meta.AppVersion != "" {
		fmt.Fprintf(out, "AppVersion:      %s\n", clean(meta.AppVersion))
	}
	fmt.Fprintf(out, "Source Kind:     %s\n", meta.Source.Kind)
	switch meta.Source.Kind {
	case ir.SourceHelmRepo:
		fmt.Fprintf(out, "Repo URL:        %s\n", clean(meta.Source.RepoURL))
	case ir.SourceOCI:
		fmt.Fprintf(out, "OCI URL:         %s\n", clean(meta.Source.FullOCIURL()))
	case ir.SourceLocal:
		fmt.Fprintf(out, "Local Path:      %s\n", clean(meta.Source.LocalPath))
	}
	if meta.HomeURL != "" {
		fmt.Fprintf(out, "Home:            %s\n", clean(meta.HomeURL))
	}
	if meta.Description != "" {
		fmt.Fprintf(out, "Description:     %s\n", clean(meta.Description))
	}
	fmt.Fprintf(out, "Default Values:  %d bytes\n", len(meta.DefaultValuesYAML))
	fmt.Fprintf(out, "Values Schema:   %v\n", meta.HasValuesSchema || meta.ValuesSchemaJSON != "")

	if len(meta.AvailableVersions) > 0 {
		limit := min(5, len(meta.AvailableVersions))
		vers := make([]string, 0, limit)
		for i := 0; i < limit; i++ {
			vers = append(vers, clean(meta.AvailableVersions[i].Version))
		}
		fmt.Fprintf(out, "Versions (%d):   %s\n", len(meta.AvailableVersions), strings.Join(vers, ", "))
	}
	if meta.SecuritySummary != nil {
		s := meta.SecuritySummary
		fmt.Fprintf(out, "Security Report: critical=%d high=%d medium=%d low=%d unknown=%d\n",
			s.Critical, s.High, s.Medium, s.Low, s.Unknown)
	}
}

func ensureTrailingNewline(s string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}
