package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"sextant/internal/sources"
	"sextant/internal/sources/artifacthub"
)

type searchFlags struct {
	limit      int
	offset     int
	sort       string
	official   bool
	verified   bool
	cncf       bool
	deprecated bool
	asJSON     bool
}

func newSearchCmd() *cobra.Command {
	f := &searchFlags{}
	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "Search Helm charts on Artifact Hub",
		Args:  cobra.MaximumNArgs(1),
		Example: `  sextant search podinfo
  sextant search nginx --official --sort stars --limit 10
  sextant search prometheus --json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			query := ""
			if len(args) == 1 {
				query = args[0]
			}
			client := artifacthub.NewClient()
			res, err := client.Search(cmd.Context(), artifacthub.SearchOptions{
				Query:             query,
				Sort:              f.sort,
				Official:          f.official,
				VerifiedPublisher: f.verified,
				CNCF:              f.cncf,
				IncludeDeprecated: f.deprecated,
				Limit:             f.limit,
				Offset:            f.offset,
			})
			if err != nil {
				return err
			}

			if f.asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}

			if len(res.Packages) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No Helm charts matched your query.")
				return nil
			}

			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "PACKAGE\tVERSION\tAPP\tSTARS\tSOURCE\tFLAGS\tDESCRIPTION")
			for _, p := range res.Packages {
				srcType := "helm"
				if p.IsOCI {
					srcType = "oci"
				}
				var badges []string
				if p.Official {
					badges = append(badges, "official")
				}
				if p.VerifiedPublisher {
					badges = append(badges, "verified")
				}
				if p.CNCF {
					badges = append(badges, "cncf")
				}
				if p.HasValuesSchema {
					badges = append(badges, "schema")
				}
				if p.Deprecated {
					badges = append(badges, "deprecated")
				}
				desc := truncate(strings.Join(strings.Fields(sources.SanitizeTerminalText(p.Description, false)), " "), 60)
				fmt.Fprintf(tw, "%s/%s\t%s\t%s\t%d\t%s\t%s\t%s\n",
					sources.SanitizeTerminalText(p.RepoName, false),
					sources.SanitizeTerminalText(p.NormalizedName, false),
					sources.SanitizeTerminalText(p.Version, false),
					dashIfEmpty(sources.SanitizeTerminalText(p.AppVersion, false)),
					p.Stars, srcType, dashIfEmpty(strings.Join(badges, ",")), desc)
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "\nShowing %d of %d matching chart(s).\n", len(res.Packages), res.Total)
			return nil
		},
	}

	flags := cmd.Flags()
	flags.IntVar(&f.limit, "limit", 15, "Maximum number of results to display (1-60)")
	flags.IntVar(&f.offset, "offset", 0, "Result offset for pagination")
	flags.StringVar(&f.sort, "sort", "relevance", "Sort order: relevance, stars, last_updated")
	flags.BoolVar(&f.official, "official", false, "Filter to official charts only")
	flags.BoolVar(&f.verified, "verified", false, "Filter to verified publishers only")
	flags.BoolVar(&f.cncf, "cncf", false, "Filter to CNCF projects only")
	flags.BoolVar(&f.deprecated, "deprecated", false, "Include deprecated charts")
	flags.BoolVar(&f.asJSON, "json", false, "Output raw JSON")
	return cmd
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-3]) + "..."
}

func dashIfEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
