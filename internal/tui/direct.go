package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"sextant/internal/ir"
)

type directMode int

const (
	directHTTP directMode = iota
	directOCI
	directLocal
	directGit
)

var directGitWorkloads = []struct {
	kind  ir.WorkloadKind
	label string
}{
	{ir.WorkloadKustomize, "Kustomize"},
	{ir.WorkloadRawYAML, "Raw YAML"},
	{ir.WorkloadHelm, "Helm Chart"},
}

type directState struct {
	mode           directMode
	focusIdx       int
	inputs         []textinput.Model
	gitWorkloadIdx int
	errMsg         string
	width          int
}

func newDirectState(isDark bool) directState {
	ds := directState{width: 72}
	ds.buildInputs(isDark)
	return ds
}

func (d *directState) buildInputs(isDark bool) {
	d.inputs = make([]textinput.Model, 3)
	for i := range d.inputs {
		ti := textinput.New()
		ti.SetStyles(textinput.DefaultStyles(isDark))
		d.inputs[i] = ti
	}
	d.setMode(d.mode)
}

func (d *directState) applyTheme(isDark bool) {
	for i := range d.inputs {
		d.inputs[i].SetStyles(textinput.DefaultStyles(isDark))
	}
}

func (d *directState) resize(width int) {
	d.width = min(84, max(38, width-4))
	inputW := max(20, d.width-26)
	for i := range d.inputs {
		d.inputs[i].SetWidth(inputW)
	}
}

func (d *directState) fieldCount() int {
	switch d.mode {
	case directHTTP:
		return 3
	case directOCI:
		return 2
	case directLocal:
		return 1
	case directGit:
		return 3
	default:
		return 1
	}
}

func (d *directState) focusCount() int {
	if d.mode == directGit {
		return d.fieldCount() + 2 // inputs + workload row + submit button
	}
	return d.fieldCount() + 1
}

func (d *directState) isWorkloadRow() bool {
	return d.mode == directGit && d.focusIdx == d.fieldCount()
}

func (d *directState) submitFocusIdx() int {
	return d.focusCount() - 1
}

func (d *directState) setMode(m directMode) {
	d.mode = m
	d.errMsg = ""
	d.focusIdx = 0
	d.gitWorkloadIdx = 0
	for i := range d.inputs {
		d.inputs[i].SetValue("")
		d.inputs[i].Blur()
	}
	switch m {
	case directHTTP:
		d.inputs[0].Placeholder = "https://stefanprodan.github.io/podinfo"
		d.inputs[1].Placeholder = "podinfo"
		d.inputs[2].Placeholder = "latest (optional)"
	case directOCI:
		d.inputs[0].Placeholder = "oci://ghcr.io/stefanprodan/charts/podinfo"
		d.inputs[1].Placeholder = "latest (optional)"
	case directLocal:
		d.inputs[0].Placeholder = "./my-chart or ./my-chart-1.0.0.tgz"
	case directGit:
		d.inputs[0].Placeholder = "https://github.com/org/apps"
		d.inputs[1].Placeholder = "overlays/prod (default: .)"
		d.inputs[2].Placeholder = "main (optional)"
	}
	d.inputs[0].Focus()
}

func (d *directState) hasFocusedInput() bool {
	return d.focusIdx < d.fieldCount()
}

func (a *App) updateDirect(msg tea.Msg) (tea.Model, tea.Cmd) {
	kp, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return a, nil
	}

	switch kp.String() {
	case "esc":
		a.screen = screenHome
		return a, nil
	case "ctrl+left", "f1":
		if kp.String() == "f1" {
			a.direct.setMode(directHTTP)
		} else {
			prev := (int(a.direct.mode) + 3) % 4
			a.direct.setMode(directMode(prev))
		}
		return a, nil
	case "ctrl+right", "f2":
		if kp.String() == "f2" {
			a.direct.setMode(directOCI)
		} else {
			next := (int(a.direct.mode) + 1) % 4
			a.direct.setMode(directMode(next))
		}
		return a, nil
	case "f3":
		a.direct.setMode(directLocal)
		return a, nil
	case "f4":
		a.direct.setMode(directGit)
		return a, nil
	case "tab", "down":
		a.moveDirectFocus(1)
		return a, nil
	case "shift+tab", "up":
		a.moveDirectFocus(-1)
		return a, nil
	case "enter":
		if a.direct.mode == directGit {
			if a.direct.focusIdx < a.direct.submitFocusIdx() {
				a.moveDirectFocus(1)
				return a, nil
			}
			return a.submitDirectLoad()
		}
		if a.direct.focusIdx < a.direct.fieldCount()-1 {
			a.moveDirectFocus(1)
			return a, nil
		}
		return a.submitDirectLoad()
	}

	if a.direct.isWorkloadRow() {
		switch kp.String() {
		case "space", " ", "right", "l":
			a.direct.gitWorkloadIdx = (a.direct.gitWorkloadIdx + 1) % len(directGitWorkloads)
			return a, nil
		case "left", "h":
			n := len(directGitWorkloads)
			a.direct.gitWorkloadIdx = (a.direct.gitWorkloadIdx - 1 + n) % n
			return a, nil
		}
	}

	if a.direct.focusIdx < a.direct.fieldCount() {
		var cmd tea.Cmd
		a.direct.inputs[a.direct.focusIdx], cmd = a.direct.inputs[a.direct.focusIdx].Update(msg)
		return a, cmd
	}
	return a, nil
}

func (a *App) moveDirectFocus(delta int) {
	total := a.direct.focusCount()
	a.direct.focusIdx = (a.direct.focusIdx + delta + total) % total
	for i := 0; i < len(a.direct.inputs); i++ {
		if i == a.direct.focusIdx && i < a.direct.fieldCount() {
			a.direct.inputs[i].Focus()
		} else {
			a.direct.inputs[i].Blur()
		}
	}
}

func (a *App) submitDirectLoad() (tea.Model, tea.Cmd) {
	a.direct.errMsg = ""
	switch a.direct.mode {
	case directHTTP:
		repo := strings.TrimSpace(a.direct.inputs[0].Value())
		chart := strings.TrimSpace(a.direct.inputs[1].Value())
		ver := strings.TrimSpace(a.direct.inputs[2].Value())
		if repo == "" || chart == "" {
			a.direct.errMsg = "Both Repo URL and Chart Name are required."
			return a, nil
		}
		if a.deps.HelmRepo == nil {
			a.direct.errMsg = "Helm repo loader is not configured."
			return a, nil
		}
		loadCmd := a.startLoading(fmt.Sprintf("Loading %s from %s...", chart, repo))
		fetchCmd := func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			meta, err := a.deps.HelmRepo.LoadChart(ctx, repo, chart, ver)
			return chartLoadedMsg{meta: meta, err: err}
		}
		return a, tea.Batch(loadCmd, fetchCmd)

	case directOCI:
		ociRef := strings.TrimSpace(a.direct.inputs[0].Value())
		ver := strings.TrimSpace(a.direct.inputs[1].Value())
		if ociRef == "" {
			a.direct.errMsg = "OCI reference (oci://...) is required."
			return a, nil
		}
		if a.deps.OCI == nil {
			a.direct.errMsg = "OCI loader is not configured."
			return a, nil
		}
		loadCmd := a.startLoading("Fetching OCI chart " + ociRef + "...")
		fetchCmd := func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			meta, err := a.deps.OCI.LoadChart(ctx, ociRef, ver)
			return chartLoadedMsg{meta: meta, err: err}
		}
		return a, tea.Batch(loadCmd, fetchCmd)

	case directLocal:
		p := strings.TrimSpace(a.direct.inputs[0].Value())
		if p == "" {
			a.direct.errMsg = "Local chart directory or .tgz path is required."
			return a, nil
		}
		loadCmd := a.startLoading("Reading local chart " + p + "...")
		fetchCmd := func() tea.Msg {
			meta, err := a.deps.Local(p)
			return chartLoadedMsg{meta: meta, err: err}
		}
		return a, tea.Batch(loadCmd, fetchCmd)

	case directGit:
		repoURL := strings.TrimSpace(a.direct.inputs[0].Value())
		gitPath := strings.TrimSpace(a.direct.inputs[1].Value())
		gitRef := strings.TrimSpace(a.direct.inputs[2].Value())
		if repoURL == "" {
			a.direct.errMsg = "Git repository URL is required."
			return a, nil
		}
		if gitPath == "" {
			gitPath = "."
		}
		wk := directGitWorkloads[a.direct.gitWorkloadIdx].kind
		a.enterConfigureGitWorkload(repoURL, gitPath, gitRef, wk)
		return a, nil
	}
	return a, nil
}

func (a *App) viewDirect() string {
	tabs := []struct {
		mode  directMode
		label string
	}{
		{directHTTP, "F1 HTTP Helm Repo"},
		{directOCI, "F2 OCI Registry"},
		{directLocal, "F3 Local Chart"},
		{directGit, "F4 Git (Kustomize / YAML)"},
	}

	var tabCells []string
	for _, t := range tabs {
		if t.mode == a.direct.mode {
			tabCells = append(tabCells, a.theme.TabActive.Render(t.label))
		} else {
			tabCells = append(tabCells, a.theme.TabInactive.Render(t.label))
		}
	}

	var lines []string
	lines = append(lines, strings.Join(tabCells, "  "), "")

	labels := a.directLabels()
	for i, lbl := range labels {
		marker := "  "
		if i == a.direct.focusIdx {
			marker = "▸ "
		}
		lines = append(lines, fmt.Sprintf("%s%-18s %s", marker, lbl+":", a.direct.inputs[i].View()))
	}

	if a.direct.mode == directGit {
		marker := "  "
		if a.direct.isWorkloadRow() {
			marker = "▸ "
		}
		wl := directGitWorkloads[a.direct.gitWorkloadIdx].label
		lines = append(lines, fmt.Sprintf("%s%-18s [ %s ]  (Space/←/→)", marker, "Workload:", wl))
	}

	lines = append(lines, "")
	btnText := "[ Load Chart → ]"
	if a.direct.mode == directGit {
		btnText = "[ Configure Git Workload → ]"
	}
	if a.direct.focusIdx == a.direct.submitFocusIdx() {
		lines = append(lines, a.theme.TabActive.Render(btnText))
	} else {
		lines = append(lines, a.theme.TabInactive.Render(btnText))
	}

	if a.direct.errMsg != "" {
		lines = append(lines, "", a.theme.ErrorBox.Width(max(30, a.direct.width-6)).Render(safeText(a.direct.errMsg)))
	}

	return a.theme.ActivePanel.Width(a.direct.width).Render(strings.Join(lines, "\n"))
}

func (a *App) directLabels() []string {
	switch a.direct.mode {
	case directHTTP:
		return []string{"Repo URL", "Chart Name", "Version"}
	case directOCI:
		return []string{"OCI URI", "Version"}
	case directLocal:
		return []string{"Local Path"}
	case directGit:
		return []string{"Git Repo URL", "Path", "Branch / Ref"}
	default:
		return nil
	}
}
