package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"sextant/internal/arch"
	"sextant/internal/config"
	"sextant/internal/export"
	"sextant/internal/ir"
)

type archTab int

const (
	archTabDesigner archTab = iota
	archTabLinter
)

var archFormats = []struct {
	format ir.Format
	label  string
}{
	{ir.FormatFlux, "Flux v2"},
	{ir.FormatArgo, "Argo CD"},
	{ir.FormatFleetBundle, "Rancher Fleet (fleet.yaml)"},
	{ir.FormatFleetHelmOp, "Rancher Fleet (HelmOp)"},
}

var archTopologies = []struct {
	kind  arch.TopologyKind
	label string
}{
	{arch.TopologySingleTiered, "Single-Cluster Tiered"},
	{arch.TopologyEnvironments, "Multi-Env Base + Overlays"},
	{arch.TopologyFleetMatrix, "Multi-Cluster Matrix"},
}

const (
	archFieldFormat = iota
	archFieldTopology
	archFieldTiers
	archFieldEnvs
	archFieldGitRepo
	archFieldOutputDir
	archFieldSubmit
)

type archState struct {
	tab              archTab
	focusIdx         int
	formatIdx        int
	topologyIdx      int
	tiersInput       textinput.Model
	envsInput        textinput.Model
	gitRepoInput     textinput.Model
	outputDirInput   textinput.Model
	overwrite        bool
	written          []export.WriteReport
	lastScaffoldDir  string
	errMsg           string
	lintDirInput     textinput.Model
	lintInputFocused bool
	lintVP           viewport.Model
	lintSummary      *arch.RepoSummary
	lintLoadedDir    string
	lintErr          string
	width            int
	height           int
}

func newArchState(isDark bool, cfg *config.Config) archState {
	mk := func(val, placeholder string) textinput.Model {
		ti := textinput.New()
		ti.Placeholder = placeholder
		ti.SetValue(val)
		ti.SetStyles(textinput.DefaultStyles(isDark))
		ti.Blur()
		return ti
	}
	formatIdx := 0
	if cfg != nil {
		for i, item := range archFormats {
			if string(item.format) == cfg.DefaultFormat {
				formatIdx = i
				break
			}
		}
	}
	vp := viewport.New()
	vp.SoftWrap = true
	return archState{
		tab:              archTabDesigner,
		focusIdx:         archFieldFormat,
		formatIdx:        formatIdx,
		topologyIdx:      1, // Multi-Env Base + Overlays default
		tiersInput:       mk("crds,infrastructure,apps", "crds,infrastructure,apps"),
		envsInput:        mk("dev,staging,prod", "dev,staging,prod"),
		gitRepoInput:     mk("https://github.com/example/gitops-repo.git", "https://github.com/org/gitops-repo.git"),
		outputDirInput:   mk("./cluster-repo", "./cluster-repo"),
		lintDirInput:     mk(".", "./cluster-repo"),
		lintInputFocused: true,
		lintVP:           vp,
		width:            96,
		height:           26,
	}
}

func (s *archState) allTextInputs() []*textinput.Model {
	return []*textinput.Model{
		&s.tiersInput,
		&s.envsInput,
		&s.gitRepoInput,
		&s.outputDirInput,
		&s.lintDirInput,
	}
}

func (s *archState) applyTheme(isDark bool) {
	for _, ti := range s.allTextInputs() {
		ti.SetStyles(textinput.DefaultStyles(isDark))
	}
}

func (s *archState) resize(width, bodyHeight int) {
	s.width = max(40, width-2)
	s.height = max(12, bodyHeight-3)
	inW := max(18, min(44, s.width/2-22))
	for _, ti := range []*textinput.Model{&s.tiersInput, &s.envsInput, &s.gitRepoInput, &s.outputDirInput} {
		ti.SetWidth(inW)
	}
	s.lintDirInput.SetWidth(max(20, min(64, s.width-38)))
	s.lintVP.SetWidth(max(30, s.width-6))
	s.lintVP.SetHeight(max(6, s.height-7))
}

func (s *archState) enter() {
	s.errMsg = ""
	s.written = nil
	s.syncFocus()
}

func (s *archState) syncFocus() {
	for _, ti := range s.allTextInputs() {
		ti.Blur()
	}
	if s.tab == archTabLinter {
		if s.lintInputFocused {
			s.lintDirInput.Focus()
		}
		return
	}
	switch s.focusIdx {
	case archFieldTiers:
		s.tiersInput.Focus()
	case archFieldEnvs:
		s.envsInput.Focus()
	case archFieldGitRepo:
		s.gitRepoInput.Focus()
	case archFieldOutputDir:
		s.outputDirInput.Focus()
	}
}

func (s *archState) hasFocusedInput() bool {
	if s.tab == archTabLinter {
		return s.lintInputFocused && s.lintDirInput.Focused()
	}
	return s.focusIdx >= archFieldTiers && s.focusIdx <= archFieldOutputDir
}

func (s *archState) buildBlueprint() (*arch.Blueprint, error) {
	tiers, err := arch.ParseTiersCSV(s.tiersInput.Value())
	if err != nil {
		return nil, err
	}
	topo := archTopologies[s.topologyIdx].kind
	envs, err := arch.ParseEnvironmentsCSV(s.envsInput.Value())
	if err != nil {
		return nil, err
	}
	outDir := strings.TrimSpace(s.outputDirInput.Value())
	name := "gitops-cluster"
	if outDir != "" && outDir != "." {
		base := filepath.Base(filepath.Clean(outDir))
		if base != "" && base != "." && base != string(filepath.Separator) {
			name = ir.ToDNS1123(base)
		}
	}
	bp := &arch.Blueprint{
		Name:         name,
		Format:       archFormats[s.formatIdx].format,
		Topology:     topo,
		GitRepoURL:   strings.TrimSpace(s.gitRepoInput.Value()),
		Tiers:        tiers,
		Environments: envs,
	}
	bp.ApplyDefaults()
	if err := bp.Validate(); err != nil {
		return nil, err
	}
	return bp, nil
}

func (a *App) updateArch(msg tea.Msg) (tea.Model, tea.Cmd) {
	kp, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return a, nil
	}

	switch kp.String() {
	case "esc":
		a.screen = screenHome
		return a, nil
	case "f1":
		a.arch.tab = archTabDesigner
		a.arch.syncFocus()
		return a, nil
	case "f2":
		a.arch.tab = archTabLinter
		a.arch.lintInputFocused = true
		a.arch.syncFocus()
		dir := strings.TrimSpace(a.arch.lintDirInput.Value())
		if dir != "" && dir != a.arch.lintLoadedDir {
			a.runArchInspect(dir)
		}
		return a, nil
	}

	if a.arch.tab == archTabLinter {
		return a.updateArchLinter(kp)
	}
	return a.updateArchDesigner(kp)
}

func (a *App) updateArchDesigner(kp tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch kp.String() {
	case "tab", "down":
		a.arch.focusIdx = (a.arch.focusIdx + 1) % 7
		a.arch.syncFocus()
		return a, nil
	case "shift+tab", "up":
		a.arch.focusIdx = (a.arch.focusIdx + 6) % 7
		a.arch.syncFocus()
		return a, nil
	case "ctrl+o":
		a.arch.overwrite = !a.arch.overwrite
		a.arch.errMsg = ""
		return a, nil
	case "ctrl+g":
		return a.submitArchScaffold()
	case "enter":
		if a.arch.focusIdx == archFieldSubmit {
			return a.submitArchScaffold()
		}
		a.arch.focusIdx = (a.arch.focusIdx + 1) % 7
		a.arch.syncFocus()
		return a, nil
	}

	if a.arch.focusIdx == archFieldFormat {
		switch kp.String() {
		case "space", " ", "right", "l":
			a.arch.formatIdx = (a.arch.formatIdx + 1) % len(archFormats)
			return a, nil
		case "left", "h":
			n := len(archFormats)
			a.arch.formatIdx = (a.arch.formatIdx - 1 + n) % n
			return a, nil
		case "q":
			return a, tea.Quit
		}
		return a, nil
	}

	if a.arch.focusIdx == archFieldTopology {
		switch kp.String() {
		case "space", " ", "right", "l":
			a.cycleArchTopology(1)
			return a, nil
		case "left", "h":
			a.cycleArchTopology(-1)
			return a, nil
		case "q":
			return a, tea.Quit
		}
		return a, nil
	}

	if a.arch.focusIdx == archFieldSubmit {
		if kp.String() == "q" {
			return a, tea.Quit
		}
		return a, nil
	}

	var cmd tea.Cmd
	switch a.arch.focusIdx {
	case archFieldTiers:
		a.arch.tiersInput, cmd = a.arch.tiersInput.Update(kp)
	case archFieldEnvs:
		a.arch.envsInput, cmd = a.arch.envsInput.Update(kp)
	case archFieldGitRepo:
		a.arch.gitRepoInput, cmd = a.arch.gitRepoInput.Update(kp)
	case archFieldOutputDir:
		a.arch.outputDirInput, cmd = a.arch.outputDirInput.Update(kp)
	}
	return a, cmd
}

func (a *App) cycleArchTopology(delta int) {
	n := len(archTopologies)
	a.arch.topologyIdx = (a.arch.topologyIdx + delta + n) % n
	topo := archTopologies[a.arch.topologyIdx].kind
	curEnvs := strings.TrimSpace(a.arch.envsInput.Value())
	if topo == arch.TopologySingleTiered && curEnvs == "dev,staging,prod" {
		a.arch.envsInput.SetValue("main")
	} else if topo != arch.TopologySingleTiered && curEnvs == "main" {
		a.arch.envsInput.SetValue("dev,staging,prod")
	}
}

func (a *App) submitArchScaffold() (tea.Model, tea.Cmd) {
	a.arch.errMsg = ""
	a.arch.written = nil

	outDir := strings.TrimSpace(a.arch.outputDirInput.Value())
	if outDir == "" {
		a.arch.errMsg = "Output directory is required."
		return a, nil
	}
	bp, err := a.arch.buildBlueprint()
	if err != nil {
		a.arch.errMsg = err.Error()
		return a, nil
	}
	res, err := arch.Scaffold(bp)
	if err != nil {
		a.arch.errMsg = err.Error()
		return a, nil
	}
	if valErrs := a.deps.Validator.ValidateResult(res); len(valErrs) > 0 {
		a.arch.errMsg = valErrs[0].String()
		return a, nil
	}
	reports, err := export.WriteFiles(outDir, res.Files, a.arch.overwrite)
	if err != nil {
		a.arch.errMsg = err.Error()
		return a, nil
	}

	a.arch.written = reports
	a.arch.lastScaffoldDir = outDir
	a.exp.outputBase = outDir
	a.arch.lintDirInput.SetValue(outDir)
	a.arch.lintLoadedDir = ""
	a.runArchInspect(outDir)
	return a, a.setToast(fmt.Sprintf("Scaffolded %d file(s) to %s", len(reports), outDir), false)
}

func (a *App) updateArchLinter(kp tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch kp.String() {
	case "tab", "shift+tab":
		a.arch.lintInputFocused = !a.arch.lintInputFocused
		a.arch.syncFocus()
		return a, nil
	case "enter":
		if a.arch.lintInputFocused {
			a.runArchInspect(strings.TrimSpace(a.arch.lintDirInput.Value()))
			return a, nil
		}
	case "r":
		if !a.arch.lintInputFocused {
			a.runArchInspect(strings.TrimSpace(a.arch.lintDirInput.Value()))
			return a, nil
		}
	case "q":
		if !a.arch.lintInputFocused {
			return a, tea.Quit
		}
	}

	if a.arch.lintInputFocused {
		switch kp.String() {
		case "pgup", "pgdown":
			var cmd tea.Cmd
			a.arch.lintVP, cmd = a.arch.lintVP.Update(kp)
			return a, cmd
		}
		var cmd tea.Cmd
		a.arch.lintDirInput, cmd = a.arch.lintDirInput.Update(kp)
		return a, cmd
	}

	var cmd tea.Cmd
	a.arch.lintVP, cmd = a.arch.lintVP.Update(kp)
	return a, cmd
}

func (a *App) runArchInspect(dir string) {
	a.arch.lintErr = ""
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	summary, err := arch.InspectRepo(dir, a.deps.Registry)
	if err != nil {
		a.arch.lintErr = err.Error()
		a.arch.lintSummary = nil
		a.arch.lintVP.SetContent("")
		return
	}
	a.arch.lintLoadedDir = dir
	a.arch.lintSummary = summary
	a.arch.lintVP.SetContent(safeMultilineText(arch.FormatTree(summary)))
	a.arch.lintVP.GotoTop()
}

func (a *App) viewArch() string {
	t1 := a.theme.TabInactive.Render("F1 Blueprint Designer")
	t2 := a.theme.TabInactive.Render("F2 Repo Linter & Tree")
	if a.arch.tab == archTabDesigner {
		t1 = a.theme.TabActive.Render("F1 Blueprint Designer")
	} else {
		t2 = a.theme.TabActive.Render("F2 Repo Linter & Tree")
	}
	tabBar := t1 + "  " + t2

	if a.arch.tab == archTabLinter {
		return lipgloss.JoinVertical(lipgloss.Left, tabBar, a.viewArchLinter())
	}
	return lipgloss.JoinVertical(lipgloss.Left, tabBar, a.viewArchDesigner())
}

func (a *App) viewArchDesigner() string {
	row := func(idx int, label, body string) string {
		marker := "  "
		if a.arch.focusIdx == idx {
			marker = "▸ "
		}
		return fmt.Sprintf("%s%-14s %s", marker, label+":", body)
	}

	owBadge := "[ ] Off (Ctrl+O)"
	if a.arch.overwrite {
		owBadge = a.theme.BadgeWarn.Render("[x] Overwrite ON (Ctrl+O)")
	}

	var formLines []string
	formLines = append(formLines,
		a.theme.Title.Render("Design & Scaffold Cluster Repository"),
		"",
		row(archFieldFormat, "Format", fmt.Sprintf("[ %s ]  (Space/←/→)", archFormats[a.arch.formatIdx].label)),
		row(archFieldTopology, "Topology", fmt.Sprintf("[ %s ]  (Space/←/→)", archTopologies[a.arch.topologyIdx].label)),
		row(archFieldTiers, "Tiers", a.arch.tiersInput.View()),
		row(archFieldEnvs, "Environments", a.arch.envsInput.View()),
		row(archFieldGitRepo, "Git Repo URL", a.arch.gitRepoInput.View()),
		row(archFieldOutputDir, "Output Dir", a.arch.outputDirInput.View()),
		fmt.Sprintf("  %-14s %s", "Overwrite:", owBadge),
		"",
	)

	btn := "[ Scaffold Repository Layout ]"
	if a.arch.focusIdx == archFieldSubmit {
		formLines = append(formLines, a.theme.TabActive.Render(btn))
	} else {
		formLines = append(formLines, a.theme.TabInactive.Render(btn))
	}

	if a.arch.errMsg != "" {
		formLines = append(formLines, "", a.theme.ErrorBox.Width(max(30, min(58, a.arch.width-6))).Render(safeText(a.arch.errMsg)))
	}
	if len(a.arch.written) > 0 {
		formLines = append(formLines, "", a.theme.BadgeOK.Render(fmt.Sprintf("✓ Wrote %d file(s) to %s (including .sextant.yaml)", len(a.arch.written), safeText(a.arch.lastScaffoldDir))))
	}

	var previewText string
	if bp, err := a.arch.buildBlueprint(); err != nil {
		previewText = a.theme.BadgeErr.Render("Blueprint error: " + safeText(err.Error()))
	} else {
		previewText = safeMultilineText(arch.FormatBlueprintPreview(bp))
	}

	if a.width >= 104 {
		leftW := min(62, a.arch.width/2+4)
		rightW := max(34, a.arch.width-leftW-2)
		leftPanel := a.theme.ActivePanel.Width(leftW).Render(strings.Join(formLines, "\n"))
		rightPanel := a.theme.Panel.Width(rightW).Render(
			a.theme.Subtitle.Render("Live Topology Preview") + "\n\n" + previewText,
		)
		return lipgloss.JoinHorizontal(lipgloss.Top, leftPanel, " ", rightPanel)
	}

	return lipgloss.JoinVertical(lipgloss.Left,
		a.theme.ActivePanel.Width(a.arch.width).Render(strings.Join(formLines, "\n")),
		a.theme.Panel.Width(a.arch.width).Render(a.theme.Subtitle.Render("Live Topology Preview")+"\n"+previewText),
	)
}

func (a *App) viewArchLinter() string {
	dirMarker := "  "
	if a.arch.lintInputFocused {
		dirMarker = "▸ "
	}
	var lines []string
	lines = append(lines,
		a.theme.Title.Render("Repository Layout Tree & Anti-Pattern Linter"),
		fmt.Sprintf("%s%-14s %s   %s", dirMarker, "Repo Path:", a.arch.lintDirInput.View(), a.theme.Muted.Render("[Enter: Inspect]")),
	)
	if a.arch.lintSummary != nil {
		if a.arch.lintSummary.HasErrors() {
			lines = append(lines, a.theme.BadgeErr.Render(fmt.Sprintf("✗ %d finding(s) with errors", len(a.arch.lintSummary.Findings))))
		} else if a.arch.lintSummary.HasWarnings() {
			lines = append(lines, a.theme.BadgeWarn.Render(fmt.Sprintf("⚠ %d layout warning(s)", len(a.arch.lintSummary.Findings))))
		} else {
			lines = append(lines, a.theme.BadgeOK.Render("✓ No layout issues detected"))
		}
	}
	if a.arch.lintErr != "" {
		lines = append(lines, a.theme.ErrorBox.Width(max(30, a.arch.width-6)).Render(safeText(a.arch.lintErr)))
	}
	lines = append(lines, "", a.arch.lintVP.View())
	return a.theme.ActivePanel.Width(a.arch.width).Render(strings.Join(lines, "\n"))
}
