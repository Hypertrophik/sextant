package arch

import (
	"fmt"
	"sort"
	"strings"

	"sextant/internal/sources"
)

// FormatTree renders a human-readable summary of a repository's topology, tier DAG, workloads, and lint findings.
func FormatTree(summary *RepoSummary) string {
	if summary == nil {
		return ""
	}
	var b strings.Builder

	if summary.Blueprint != nil {
		bp := summary.Blueprint
		fmt.Fprintf(&b, "Blueprint: %s (%s / %s)\n", bp.Name, bp.Format, bp.Topology)
		if bp.GitRepoURL != "" {
			fmt.Fprintf(&b, "Git Repo:  %s (%s)\n", bp.GitRepoURL, bp.GitBranch)
		}
		b.WriteString("\nTier Reconciliation DAG:\n")
		writeTierDAG(&b, bp.Tiers)
		if len(bp.Environments) > 0 {
			envNames := make([]string, len(bp.Environments))
			for i, e := range bp.Environments {
				envNames[i] = e.Name
			}
			fmt.Fprintf(&b, "\nEnvironments: %s\n", strings.Join(envNames, ", "))
		}
	} else {
		fmt.Fprintf(&b, "Ad-hoc GitOps Repository (no %s) at %s\n", BlueprintFileName, summary.RootDir)
	}

	b.WriteString("\nDiscovered Resources:\n")
	if len(summary.Workloads) == 0 {
		b.WriteString("  (none)\n")
	} else {
		var syncRoots []DiscoveredWorkload
		var apps []DiscoveredWorkload
		for _, w := range summary.Workloads {
			if w.IsSyncRoot {
				syncRoots = append(syncRoots, w)
			} else {
				apps = append(apps, w)
			}
		}
		if len(syncRoots) > 0 {
			b.WriteString("  Sync Entrypoints:\n")
			for _, w := range syncRoots {
				extra := ""
				if w.SyncPath != "" {
					extra += " -> " + w.SyncPath
				}
				if len(w.DependsOn) > 0 {
					extra += " [dependsOn: " + strings.Join(w.DependsOn, ", ") + "]"
				}
				if w.SyncWave != "" {
					extra += " [wave: " + w.SyncWave + "]"
				}
				fmt.Fprintf(&b, "    • %-17s %-20s (%s)%s\n", w.Kind, w.Name, w.FilePath, extra)
			}
		}
		if len(apps) > 0 {
			b.WriteString("  Workloads:\n")
			for _, w := range apps {
				wave := ""
				if w.SyncWave != "" {
					wave = " [wave: " + w.SyncWave + "]"
				}
				fmt.Fprintf(&b, "    • %-17s %-20s (%s)%s\n", w.Kind, w.Name, w.FilePath, wave)
			}
		}
	}

	b.WriteString("\nLayout Lint:\n")
	if len(summary.Findings) == 0 {
		b.WriteString("  ✓ No layout issues detected\n")
	} else {
		for _, f := range summary.Findings {
			fmt.Fprintf(&b, "  • %s\n", f.String())
		}
	}
	return sources.SanitizeTerminalText(b.String(), true)
}

// FormatBlueprintPreview renders an in-memory tree and tier DAG preview for a Blueprint before writing to disk.
func FormatBlueprintPreview(bp *Blueprint) string {
	if bp == nil {
		return ""
	}
	res, err := Scaffold(bp)
	if err != nil {
		return "Invalid blueprint: " + err.Error()
	}

	copyBP := *bp
	copyBP.ApplyDefaults()

	var b strings.Builder
	fmt.Fprintf(&b, "Format: %s   Topology: %s\n", copyBP.Format, copyBP.Topology)
	b.WriteString("\nTier Reconciliation DAG:\n")
	writeTierDAG(&b, copyBP.Tiers)

	b.WriteString("\nPlanned Repository Layout:\n")
	paths := make([]string, 0, len(res.Files))
	for _, f := range res.Files {
		paths = append(paths, f.Path)
	}
	sort.Strings(paths)
	for _, p := range paths {
		fmt.Fprintf(&b, "  • %s\n", p)
	}
	return sources.SanitizeTerminalText(b.String(), true)
}

func writeTierDAG(b *strings.Builder, tiers []TierSpec) {
	sorted := append([]TierSpec(nil), tiers...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Order < sorted[j].Order
	})
	for _, t := range sorted {
		var tags []string
		if len(t.DependsOn) > 0 {
			tags = append(tags, "dependsOn: "+strings.Join(t.DependsOn, ", "))
		}
		if t.Wait {
			tags = append(tags, "wait")
		}
		suffix := ""
		if len(tags) > 0 {
			suffix = " (" + strings.Join(tags, ", ") + ")"
		}
		fmt.Fprintf(b, "  [%d] %s%s\n", t.Order, t.Name, suffix)
	}
}
