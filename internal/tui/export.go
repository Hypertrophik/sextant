package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"sextant/internal/arch"
	"sextant/internal/config"
	"sextant/internal/export"
	"sextant/internal/ir"
)

type exportState struct {
	dirInput       textinput.Model
	outputBase     string
	overwrite      bool
	registerParent bool
	written        []export.WriteReport
	parentUpdated  string
	errMsg         string
	width          int

	bpRoot     string
	bp         *arch.Blueprint
	tierIdx    int
	envIdx     int
	planned    *arch.PlacementPlan
	plannedRes *ir.RenderResult
	plannedErr string
}

func newExportState(isDark bool, cfg *config.Config) exportState {
	if cfg == nil {
		cfg = config.Defaults()
	}
	base := strings.TrimSpace(cfg.DefaultOutputBase)
	if base == "" {
		base = "./deploy"
	}
	ti := textinput.New()
	ti.Placeholder = filepath.Join(base, "app")
	ti.SetStyles(textinput.DefaultStyles(isDark))
	ti.Focus()
	return exportState{
		dirInput:       ti,
		outputBase:     base,
		registerParent: true,
		width:          84,
	}
}

func (e *exportState) applyTheme(isDark bool) {
	e.dirInput.SetStyles(textinput.DefaultStyles(isDark))
}

func (e *exportState) resize(width int) {
	e.width = min(90, max(40, width-4))
	e.dirInput.SetWidth(max(20, e.width-24))
}

func (a *App) enterExport() {
	name := "app"
	if a.cfg.meta != nil {
		name = ir.ToDNS1123(a.cfg.releaseInput.Value())
	}
	base := a.exp.outputBase
	if base == "" {
		base = "./deploy"
	}
	defaultDir := filepath.Join(base, name)

	a.exp.written = nil
	a.exp.parentUpdated = ""
	a.exp.errMsg = ""
	a.exp.clearBlueprint()

	a.exp.dirInput.SetValue(defaultDir)
	a.exp.dirInput.Focus()

	for _, candidate := range []string{defaultDir, base, a.arch.lastScaffoldDir} {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		if root, bp, ok := arch.FindBlueprintUpwards(candidate); ok {
			a.exp.attachBlueprint(a, root, bp, true)
			break
		}
	}
	a.screen = screenExport
}

func (e *exportState) clearBlueprint() {
	e.bpRoot = ""
	e.bp = nil
	e.tierIdx = 0
	e.envIdx = 0
	e.planned = nil
	e.plannedRes = nil
	e.plannedErr = ""
}

func (e *exportState) attachBlueprint(a *App, root string, bp *arch.Blueprint, updateDirInput bool) {
	e.bpRoot = root
	e.bp = bp
	e.tierIdx = max(0, len(bp.Tiers)-1)
	e.envIdx = 0
	e.refreshBlueprintPlan(a)
	if updateDirInput && e.planned != nil {
		e.dirInput.SetValue(filepath.Join(e.bpRoot, e.planned.AppRelDir))
	}
}

func (e *exportState) selectedEnvName() string {
	if e.bp == nil || e.envIdx <= 0 || e.envIdx > len(e.bp.Environments) {
		return "all"
	}
	return e.bp.Environments[e.envIdx-1].Name
}

func (e *exportState) selectedTierName() string {
	if e.bp == nil || len(e.bp.Tiers) == 0 {
		return ""
	}
	if e.tierIdx < 0 || e.tierIdx >= len(e.bp.Tiers) {
		e.tierIdx = len(e.bp.Tiers) - 1
	}
	return e.bp.Tiers[e.tierIdx].Name
}

func (e *exportState) refreshBlueprintPlan(a *App) {
	e.planned = nil
	e.plannedRes = nil
	e.plannedErr = ""
	if e.bp == nil {
		return
	}
	spec, err := a.buildDeploymentSpec()
	if err != nil {
		e.plannedErr = err.Error()
		return
	}
	plan, res, err := arch.PlanPlacement(e.bp, a.deps.Registry, spec, arch.PlacementOptions{
		Tier:        e.selectedTierName(),
		Environment: e.selectedEnvName(),
		RenderOpts:  a.preview.opts,
	})
	if err != nil {
		e.plannedErr = err.Error()
		return
	}
	e.planned = plan
	e.plannedRes = res
}

func (e *exportState) matchesBlueprintPlacementPath() bool {
	if e.bp == nil || e.planned == nil {
		return false
	}
	dir := strings.TrimSpace(e.dirInput.Value())
	if dir == "" {
		return false
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = filepath.Clean(dir)
	}
	target := filepath.Join(e.bpRoot, e.planned.AppRelDir)
	absTarget, err := filepath.Abs(target)
	if err != nil {
		absTarget = filepath.Clean(target)
	}
	return absDir == absTarget
}

func (a *App) updateExport(msg tea.Msg) (tea.Model, tea.Cmd) {
	kp, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return a, nil
	}

	switch kp.String() {
	case "esc":
		a.screen = screenPreview
		return a, nil
	case "tab", "ctrl+o":
		a.exp.overwrite = !a.exp.overwrite
		a.exp.errMsg = ""
		return a, nil
	case "ctrl+p":
		a.exp.registerParent = !a.exp.registerParent
		return a, nil
	case "ctrl+t":
		if a.exp.bp != nil && len(a.exp.bp.Tiers) > 0 {
			a.exp.tierIdx = (a.exp.tierIdx + 1) % len(a.exp.bp.Tiers)
			a.exp.refreshBlueprintPlan(a)
			if a.exp.planned != nil {
				a.exp.dirInput.SetValue(filepath.Join(a.exp.bpRoot, a.exp.planned.AppRelDir))
			}
			a.exp.written = nil
			a.exp.errMsg = ""
		}
		return a, nil
	case "ctrl+e":
		if a.exp.bp != nil {
			n := len(a.exp.bp.Environments) + 1
			a.exp.envIdx = (a.exp.envIdx + 1) % n
			a.exp.refreshBlueprintPlan(a)
			if a.exp.planned != nil {
				a.exp.dirInput.SetValue(filepath.Join(a.exp.bpRoot, a.exp.planned.AppRelDir))
			}
			a.exp.written = nil
			a.exp.errMsg = ""
		}
		return a, nil
	case "ctrl+s":
		return a, a.saveCurrentDefaults()
	case "enter":
		if a.exp.matchesBlueprintPlacementPath() {
			if a.exp.plannedErr != "" {
				a.exp.errMsg = a.exp.plannedErr
				return a, nil
			}
			reports, updatedKust, err := arch.ExecutePlacement(a.exp.bpRoot, a.exp.planned, a.exp.overwrite)
			if err != nil {
				a.exp.errMsg = err.Error()
				a.exp.written = nil
				return a, nil
			}
			a.exp.errMsg = ""
			a.exp.written = reports
			a.exp.parentUpdated = strings.Join(updatedKust, ", ")
			return a, a.setToast(fmt.Sprintf("Placed %d file(s) in tier %s (%s)", len(reports), a.exp.planned.Tier.Name, a.exp.planned.Environment), false)
		}

		if a.preview.result == nil {
			return a, nil
		}
		dir := strings.TrimSpace(a.exp.dirInput.Value())
		reports, err := export.WriteFiles(dir, a.preview.result.Files, a.exp.overwrite)
		if err != nil {
			a.exp.errMsg = err.Error()
			a.exp.written = nil
			return a, nil
		}
		a.exp.errMsg = ""
		a.exp.written = reports
		a.exp.parentUpdated = ""
		if a.exp.registerParent {
			if parentPath, found := export.FindParentKustomization(dir); found {
				if added, regErr := export.RegisterInParentKustomization(parentPath, filepath.Base(dir)); regErr == nil && added {
					a.exp.parentUpdated = parentPath
				}
			}
		}
		return a, a.setToast(fmt.Sprintf("Exported %d file(s) to %s", len(reports), dir), false)
	}

	if kp.String() == "q" && !a.exp.dirInput.Focused() {
		return a, tea.Quit
	}

	var cmd tea.Cmd
	a.exp.dirInput, cmd = a.exp.dirInput.Update(msg)
	typedDir := strings.TrimSpace(a.exp.dirInput.Value())
	root, bp, locErr := arch.LocateBlueprint(typedDir)
	switch {
	case locErr == nil:
		if root != a.exp.bpRoot {
			a.exp.attachBlueprint(a, root, bp, false)
		}
	default:
		if a.exp.bp != nil {
			a.exp.clearBlueprint()
		}
		// Surface a present-but-broken .sextant.yaml instead of silently exporting without placement.
		if !errors.Is(locErr, arch.ErrBlueprintNotFound) {
			a.exp.errMsg = locErr.Error()
		} else if strings.Contains(a.exp.errMsg, arch.BlueprintFileName) {
			a.exp.errMsg = ""
		}
	}
	return a, cmd
}

func (a *App) saveCurrentDefaults() tea.Cmd {
	cfg := config.Defaults()
	if a.deps.Config != nil {
		copyCfg := *a.deps.Config
		cfg = &copyCfg
	}
	cfg.DefaultFormat = string(a.preview.format)
	if a.cfg.productionPreset {
		cfg.DefaultPreset = "production"
	} else {
		cfg.DefaultPreset = "minimal"
	}
	if iv := strings.TrimSpace(a.cfg.intervalInput.Value()); iv != "" {
		cfg.DefaultInterval = iv
	}
	if dir := strings.TrimSpace(a.exp.dirInput.Value()); dir != "" {
		if parent := filepath.Dir(filepath.Clean(dir)); parent != "" && parent != "." {
			cfg.DefaultOutputBase = parent
			a.exp.outputBase = parent
		}
	}
	cfg.IncludeKustomization = a.preview.opts.IncludeKustomization
	cfg.IncludeNamespace = a.preview.opts.IncludeNamespace
	cfg.ArgoProject = strings.TrimSpace(a.cfg.argoProjectInput.Value())
	cfg.ArgoDestination = strings.TrimSpace(a.cfg.argoDestInput.Value())
	cfg.ArgoIncludeRepoSecret = a.preview.opts.ArgoIncludeRepoSecret
	cfg.FleetDefaultTarget = strings.TrimSpace(a.cfg.fleetTargetInput.Value())
	cfg.FleetGitRepoURL = strings.TrimSpace(a.cfg.fleetGitRepoInput.Value())

	if err := config.Save(a.deps.ConfigPath, cfg); err != nil {
		return a.setToast("Save defaults failed: "+err.Error(), true)
	}
	a.deps.Config = cfg
	return a.setToast("Saved workspace defaults to config", false)
}

func (a *App) viewExport() string {
	dir := strings.TrimSpace(a.exp.dirInput.Value())
	var lines []string
	lines = append(lines,
		a.theme.Title.Render("Export Generated GitOps Manifests"),
		"",
		fmt.Sprintf("Output Directory: %s", a.exp.dirInput.View()),
	)

	if a.exp.bp != nil {
		envDisplay := a.exp.selectedEnvName()
		if envDisplay == "all" {
			envDisplay = "all (base)"
		}
		lines = append(lines,
			fmt.Sprintf("Blueprint:        %s", a.theme.BadgeInfo.Render(safeText(fmt.Sprintf("%s (%s / %s)", a.exp.bp.Name, a.exp.bp.Format, a.exp.bp.Topology)))),
			fmt.Sprintf("Placement:        Tier [Ctrl+T]: %s   Env [Ctrl+E]: %s",
				a.theme.BadgeOK.Render(safeText(a.exp.selectedTierName())),
				a.theme.BadgeOK.Render(safeText(envDisplay)),
			),
		)
	}

	owLabel := "[ ] Off (Tab / Ctrl+O to toggle)"
	if a.exp.overwrite {
		owLabel = a.theme.BadgeWarn.Render("[x] Overwrite existing files enabled")
	}
	lines = append(lines, fmt.Sprintf("Overwrite:        %s", owLabel))

	useBlueprint := a.exp.matchesBlueprintPlacementPath()
	if useBlueprint && a.exp.planned != nil {
		for _, reg := range a.exp.planned.Registrations {
			lines = append(lines, fmt.Sprintf("Parent Kustomize: %s",
				a.theme.BadgeOK.Render(safeText(fmt.Sprintf("[x] Will register %q in %s", reg.ChildEntry, reg.KustomizationRelPath)))))
		}
	} else if parentPath, found := export.FindParentKustomization(dir); found {
		regLabel := "[ ] Disabled (Ctrl+P to toggle)"
		if a.exp.registerParent {
			regLabel = a.theme.BadgeOK.Render(safeText(fmt.Sprintf("[x] Will add %q to %s", filepath.Base(dir), parentPath)))
		}
		lines = append(lines, fmt.Sprintf("Parent Kustomize: %s", regLabel))
	}
	lines = append(lines, "")

	if useBlueprint && a.exp.planned != nil {
		lines = append(lines, a.theme.Subtitle.Render("Files to Write:"))
		for _, f := range a.exp.planned.Files {
			target := filepath.Join(a.exp.bpRoot, filepath.FromSlash(f.Path))
			lines = append(lines, fmt.Sprintf("  • %-36s %s", safeText(f.Path), a.fileWriteBadge(target)))
		}
	} else if a.preview.result != nil {
		lines = append(lines, a.theme.Subtitle.Render("Files to Write:"))
		for _, f := range a.preview.result.Files {
			target := filepath.Join(dir, f.Path)
			lines = append(lines, fmt.Sprintf("  • %-28s %s", safeText(target), a.fileWriteBadge(target)))
		}
	}

	if a.exp.errMsg != "" {
		lines = append(lines, "", a.theme.ErrorBox.Width(max(30, a.exp.width-6)).Render(safeText(a.exp.errMsg)))
	} else if useBlueprint && a.exp.plannedErr != "" {
		lines = append(lines, "", a.theme.ErrorBox.Width(max(30, a.exp.width-6)).Render(safeText(a.exp.plannedErr)))
	}

	if len(a.exp.written) > 0 {
		lines = append(lines, "", a.theme.BadgeOK.Render("Successfully wrote:"))
		for _, r := range a.exp.written {
			lines = append(lines, fmt.Sprintf("  ✓ %s (%d bytes)", safeText(r.Path), r.Bytes))
		}
		if a.exp.parentUpdated != "" {
			lines = append(lines, a.theme.BadgeOK.Render("  ✓ Updated "+safeText(a.exp.parentUpdated)))
		}
		name := "app"
		if a.cfg.meta != nil {
			name = ir.ToDNS1123(a.cfg.releaseInput.Value())
		}
		lines = append(lines, "",
			a.theme.BadgeInfo.Render(fmt.Sprintf("Next: git add %s && git commit -m %q", dir, fmt.Sprintf("deploy(%s): add %s manifests", name, a.preview.format))),
			a.theme.Muted.Render("Press Esc to switch target format and export another, Ctrl+S to save defaults, or Ctrl+C to exit."),
		)
	} else {
		lines = append(lines, "", a.theme.TabActive.Render("[ Press Enter to Write Files ]  ")+a.theme.Muted.Render("  [Ctrl+S: Save Workspace Defaults]"))
	}

	return a.theme.ActivePanel.Width(a.exp.width).Render(strings.Join(lines, "\n"))
}

func (a *App) fileWriteBadge(target string) string {
	if _, err := os.Stat(target); err == nil {
		if a.exp.overwrite {
			return a.theme.BadgeWarn.Render("OVERWRITE")
		}
		return a.theme.BadgeErr.Render("EXISTS")
	}
	return a.theme.BadgeOK.Render("NEW")
}
