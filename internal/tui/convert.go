package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"sextant/internal/formats"
	"sextant/internal/ir"
)

type convertSourceChoice struct {
	label  string
	format ir.Format
}

var convertFormatChoices = []convertSourceChoice{
	{label: "Auto-detect", format: ""},
	{label: "Flux v2", format: ir.FormatFlux},
	{label: "Argo CD", format: ir.FormatArgo},
	{label: "Fleet (fleet.yaml)", format: ir.FormatFleetBundle},
	{label: "Fleet (HelmOp)", format: ir.FormatFleetHelmOp},
}

type convertState struct {
	pathInput  textinput.Model
	formatIdx  int
	focusIdx   int // 0=path, 1=source format, 2=load button
	errMsg     string
	parsed     *ir.ParseResult
	pickCursor int
	picking    bool
	width      int
}

func newConvertState(isDark bool) convertState {
	ti := textinput.New()
	ti.Placeholder = "./deploy/my-app or ./application.yaml"
	ti.SetStyles(textinput.DefaultStyles(isDark))
	ti.Focus()
	return convertState{
		pathInput: ti,
		width:     86,
	}
}

func (c *convertState) applyTheme(isDark bool) {
	c.pathInput.SetStyles(textinput.DefaultStyles(isDark))
}

func (c *convertState) resize(width int) {
	c.width = min(92, max(40, width-4))
	c.pathInput.SetWidth(max(22, c.width-24))
}

func (c *convertState) reset() {
	c.errMsg = ""
	c.parsed = nil
	c.picking = false
	c.pickCursor = 0
	c.focusIdx = 0
	c.pathInput.Focus()
}

func (c *convertState) hasFocusedInput() bool {
	return !c.picking && c.focusIdx == 0 && c.pathInput.Focused()
}

func (a *App) updateConvert(msg tea.Msg) (tea.Model, tea.Cmd) {
	kp, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return a, nil
	}

	if a.convert.picking && a.convert.parsed != nil {
		switch kp.String() {
		case "esc":
			a.convert.picking = false
			a.convert.focusIdx = 0
			a.convert.pathInput.Focus()
			return a, nil
		case "up", "k":
			if a.convert.pickCursor > 0 {
				a.convert.pickCursor--
			}
			return a, nil
		case "down", "j":
			if a.convert.pickCursor < len(a.convert.parsed.Specs)-1 {
				a.convert.pickCursor++
			}
			return a, nil
		case "enter":
			spec := a.convert.parsed.Specs[a.convert.pickCursor]
			a.enterConfigureFromParsed(spec, a.convert.parsed.Diagnostics)
			return a, a.setToast(fmt.Sprintf("Loaded %s (%s)", spec.Name, a.convert.parsed.SourceFormat), false)
		}
		return a, nil
	}

	switch kp.String() {
	case "esc":
		a.screen = screenHome
		return a, nil
	case "tab", "down":
		a.moveConvertFocus(1)
		return a, nil
	case "shift+tab", "up":
		a.moveConvertFocus(-1)
		return a, nil
	case "ctrl+f":
		a.convert.formatIdx = (a.convert.formatIdx + 1) % len(convertFormatChoices)
		return a, nil
	case "enter":
		if a.convert.focusIdx == 1 {
			a.convert.formatIdx = (a.convert.formatIdx + 1) % len(convertFormatChoices)
			return a, nil
		}
		return a.submitConvertParse()
	}

	if a.convert.focusIdx == 1 {
		switch kp.String() {
		case "space", " ", "right", "l":
			a.convert.formatIdx = (a.convert.formatIdx + 1) % len(convertFormatChoices)
			return a, nil
		case "left", "h":
			n := len(convertFormatChoices)
			a.convert.formatIdx = (a.convert.formatIdx - 1 + n) % n
			return a, nil
		}
	}

	if a.convert.focusIdx == 0 {
		var cmd tea.Cmd
		a.convert.pathInput, cmd = a.convert.pathInput.Update(msg)
		return a, cmd
	}
	return a, nil
}

func (a *App) moveConvertFocus(delta int) {
	a.convert.focusIdx = (a.convert.focusIdx + delta + 3) % 3
	if a.convert.focusIdx == 0 {
		a.convert.pathInput.Focus()
	} else {
		a.convert.pathInput.Blur()
	}
}

func (a *App) submitConvertParse() (tea.Model, tea.Cmd) {
	path := strings.TrimSpace(a.convert.pathInput.Value())
	if path == "" {
		a.convert.errMsg = "Please provide a path to a GitOps YAML file or directory."
		return a, nil
	}

	inputFiles, err := formats.ReadInputFiles(path)
	if err != nil {
		a.convert.errMsg = err.Error()
		return a, nil
	}

	forced := convertFormatChoices[a.convert.formatIdx].format
	parsed, err := a.deps.Registry.ParseAuto(inputFiles, forced)
	if err != nil {
		a.convert.errMsg = err.Error()
		return a, nil
	}
	a.convert.errMsg = ""
	a.convert.parsed = parsed

	if len(parsed.Specs) == 1 {
		spec := parsed.Specs[0]
		a.enterConfigureFromParsed(spec, parsed.Diagnostics)
		return a, a.setToast(fmt.Sprintf("Parsed %s manifest (%s)", parsed.SourceFormat, spec.Name), false)
	}

	a.convert.picking = true
	a.convert.pickCursor = 0
	a.convert.pathInput.Blur()
	return a, nil
}

func (a *App) viewConvert() string {
	if a.convert.picking && a.convert.parsed != nil {
		var lines []string
		lines = append(lines,
			a.theme.Title.Render(fmt.Sprintf("Detected %s — Select Deployment to Translate", a.convert.parsed.SourceFormat)),
			"",
		)
		innerW := max(30, a.convert.width-6)
		for i, s := range a.convert.parsed.Specs {
			row := safeText(fmt.Sprintf("%-22s kind=%-9s ns=%-14s source=%s", s.Name, s.EffectiveWorkloadKind(), s.TargetNamespace, s.Source.Kind))
			if i == a.convert.pickCursor {
				lines = append(lines, a.theme.SelectedRow.Width(innerW).Render("▸ "+row))
			} else {
				lines = append(lines, a.theme.NormalRow.Width(innerW).Render("  "+row))
			}
		}
		lines = append(lines, "", a.theme.Muted.Render("Press Enter to translate selected deployment, Esc to go back."))
		return a.theme.ActivePanel.Width(a.convert.width).Render(strings.Join(lines, "\n"))
	}

	choice := convertFormatChoices[a.convert.formatIdx]
	row := func(idx int, label, body string) string {
		marker := "  "
		if a.convert.focusIdx == idx {
			marker = "▸ "
		}
		return fmt.Sprintf("%s%-16s %s", marker, label+":", body)
	}

	fmtDisplay := fmt.Sprintf("[ %s ]  (Space/←/→ or Ctrl+F)", choice.label)
	lines := []string{
		a.theme.Title.Render("Translate Existing GitOps Manifests"),
		a.theme.Muted.Render("Load a Flux v2, Argo CD, or Rancher Fleet file/directory to convert into any target format."),
		"",
		row(0, "Manifest Path", a.convert.pathInput.View()),
		row(1, "Source Format", fmtDisplay),
		"",
	}

	btn := "[ Parse & Translate → ]"
	if a.convert.focusIdx == 2 {
		lines = append(lines, a.theme.TabActive.Render(btn))
	} else {
		lines = append(lines, a.theme.TabInactive.Render(btn))
	}

	if a.convert.errMsg != "" {
		lines = append(lines, "", a.theme.ErrorBox.Width(max(30, a.convert.width-6)).Render(safeText(a.convert.errMsg)))
	}

	return a.theme.ActivePanel.Width(a.convert.width).Render(strings.Join(lines, "\n"))
}
