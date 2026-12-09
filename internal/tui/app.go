package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"sextant/internal/helmtemplate"
	"sextant/internal/ir"
	"sextant/internal/sources"
)

type screen int

const (
	screenHome screen = iota
	screenArtifactHub
	screenDirectSource
	screenConvert
	screenConfigure
	screenPreview
	screenExport
	screenArch
)

func (s screen) label() string {
	switch s {
	case screenHome:
		return "Home"
	case screenArtifactHub:
		return "Artifact Hub"
	case screenDirectSource:
		return "Direct Source"
	case screenConvert:
		return "Translate GitOps"
	case screenConfigure:
		return "Configure"
	case screenPreview:
		return "Preview"
	case screenExport:
		return "Export"
	case screenArch:
		return "Repo Architect"
	default:
		return ""
	}
}

type chartLoadedMsg struct {
	meta *sources.ChartMetadata
	err  error
}

type clearToastMsg struct {
	seq int
}

// App is the top-level Bubble Tea v2 model coordinating all TUI screens.
type App struct {
	deps   Deps
	screen screen
	width  int
	height int
	isDark bool
	theme  Theme

	showHelp bool
	spinner  spinner.Model
	loading  bool
	loadText string

	toast      string
	toastIsErr bool
	toastSeq   int

	home    homeState
	browser browserState
	direct  directState
	convert convertState
	cfg     configureState
	preview previewState
	exp     exportState
	arch    archState
}

// NewApp constructs an initialized TUI App ready for Run or headless testing.
func NewApp(deps Deps) *App {
	deps = deps.withDefaults()
	sp := spinner.New(spinner.WithSpinner(spinner.Dot))
	theme := NewTheme(true)
	sp.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("#60A5FA"))

	app := &App{
		deps:    deps,
		screen:  screenHome,
		width:   100,
		height:  32,
		isDark:  true,
		theme:   theme,
		spinner: sp,
	}
	app.home = newHomeState()
	app.browser = newBrowserState(true)
	app.direct = newDirectState(true)
	app.convert = newConvertState(true)
	app.cfg = newConfigureState(true, deps.Config)
	app.preview = newPreviewState(deps.Config)
	app.exp = newExportState(true, deps.Config)
	app.arch = newArchState(true, deps.Config)
	app.resizeComponents()
	return app
}

// Run launches the interactive Bubble Tea v2 program on the terminal.
func Run(deps Deps) error {
	p := tea.NewProgram(NewApp(deps))
	_, err := p.Run()
	return err
}

// Init requests terminal background color detection and starts the spinner tick.
func (a *App) Init() tea.Cmd {
	return tea.Batch(tea.RequestBackgroundColor, a.spinner.Tick)
}

// Update handles global terminal events, async messages, and screen-specific updates.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width = max(40, msg.Width)
		a.height = max(14, msg.Height)
		a.resizeComponents()
		return a, nil

	case tea.BackgroundColorMsg:
		a.isDark = msg.IsDark()
		a.applyTheme()
		return a, nil

	case spinner.TickMsg:
		if !a.loading {
			return a, nil
		}
		var cmd tea.Cmd
		a.spinner, cmd = a.spinner.Update(msg)
		return a, cmd

	case clearToastMsg:
		if msg.seq == a.toastSeq {
			a.toast = ""
		}
		return a, nil

	case chartLoadedMsg:
		a.loading = false
		a.loadText = ""
		if msg.err != nil {
			switch a.screen {
			case screenArtifactHub:
				a.browser.errMsg = msg.err.Error()
			case screenDirectSource:
				a.direct.errMsg = msg.err.Error()
			default:
				return a, a.setToast(msg.err.Error(), true)
			}
			return a, nil
		}
		a.enterConfigure(msg.meta)
		return a, nil

	case helmTemplateRenderedMsg:
		if msg.seq != a.preview.tplSeq {
			return a, nil
		}
		a.loading = false
		a.loadText = ""
		if msg.err != nil {
			a.preview.tplErr = msg.err.Error()
			a.preview.tplFiles = nil
			a.preview.tplCacheKey = ""
			a.preview.refreshHighlight(a.isDark)
			return a, nil
		}
		a.preview.tplErr = ""
		a.preview.tplCacheKey = msg.cacheKey
		files := make([]ir.GeneratedFile, 0, len(msg.res.Files)+2)
		if len(msg.res.Files) > 0 {
			files = append(files, ir.GeneratedFile{
				Path:    "all-manifests.yaml",
				Content: helmtemplate.FormatCombinedYAML(msg.res),
			})
			for _, f := range msg.res.Files {
				files = append(files, ir.GeneratedFile{
					Path:    f.Path,
					Content: f.Content,
				})
			}
		}
		if msg.res.Notes != "" {
			files = append(files, ir.GeneratedFile{
				Path:    "NOTES.txt",
				Content: msg.res.Notes + "\n",
			})
		}
		a.preview.tplFiles = files
		a.preview.tplFileIdx = 0
		a.preview.resize(a.width, a.bodyHeight())
		a.preview.refreshHighlight(a.isDark)
		return a, nil

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return a, tea.Quit
		}
		if a.showHelp {
			switch msg.String() {
			case "?", "esc", "q", "enter":
				a.showHelp = false
			}
			return a, nil
		}
		if msg.String() == "?" && !a.hasFocusedInput() {
			a.showHelp = true
			return a, nil
		}
	}

	switch a.screen {
	case screenHome:
		return a.updateHome(msg)
	case screenArtifactHub:
		return a.updateBrowser(msg)
	case screenDirectSource:
		return a.updateDirect(msg)
	case screenConvert:
		return a.updateConvert(msg)
	case screenConfigure:
		return a.updateConfigure(msg)
	case screenPreview:
		return a.updatePreview(msg)
	case screenExport:
		return a.updateExport(msg)
	case screenArch:
		return a.updateArch(msg)
	default:
		return a, nil
	}
}

// View renders the full-screen terminal UI inside a Bubble Tea v2 tea.View.
func (a *App) View() tea.View {
	var body string
	if a.showHelp {
		body = a.renderFrame(a.renderHelpOverlay())
	} else {
		switch a.screen {
		case screenHome:
			body = a.renderFrame(a.viewHome())
		case screenArtifactHub:
			body = a.renderFrame(a.viewBrowser())
		case screenDirectSource:
			body = a.renderFrame(a.viewDirect())
		case screenConvert:
			body = a.renderFrame(a.viewConvert())
		case screenConfigure:
			body = a.renderFrame(a.viewConfigure())
		case screenPreview:
			body = a.renderFrame(a.viewPreview())
		case screenExport:
			body = a.renderFrame(a.viewExport())
		case screenArch:
			body = a.renderFrame(a.viewArch())
		}
	}

	v := tea.NewView(body)
	v.AltScreen = true
	v.WindowTitle = "Sextant"
	return v
}

func (a *App) renderFrame(mainContent string) string {
	headerLeft := a.theme.Header.Render("Sextant")
	breadcrumb := a.theme.Breadcrumb.Render("› " + a.screen.label())
	statusRight := ""
	if a.loading {
		statusRight = a.theme.BadgeInfo.Render(a.spinner.View() + " " + a.loadText)
	}
	headerLine := lipgloss.JoinHorizontal(lipgloss.Top, headerLeft, breadcrumb)
	if statusRight != "" {
		gap := max(1, a.width-lipgloss.Width(headerLine)-lipgloss.Width(statusRight)-2)
		headerLine = headerLine + strings.Repeat(" ", gap) + statusRight
	}

	var sections []string
	sections = append(sections, headerLine)
	if a.toast != "" {
		if a.toastIsErr {
			sections = append(sections, a.theme.ToastErr.Render("✗ "+a.toast))
		} else {
			sections = append(sections, a.theme.ToastOK.Render("✓ "+a.toast))
		}
	}
	sections = append(sections, mainContent)
	sections = append(sections, a.theme.Footer.Render(a.footerHints()))

	return lipgloss.JoinVertical(lipgloss.Left, sections...)
}

func (a *App) renderHelpOverlay() string {
	lines := []string{
		a.theme.Title.Render("Keyboard Shortcuts"),
		"",
		fmt.Sprintf("%s  Toggle this help overlay", a.theme.FooterKey.Render("?")),
		fmt.Sprintf("%s  Move selection / scroll", a.theme.FooterKey.Render("↑/↓, j/k")),
		fmt.Sprintf("%s  Next / previous field or tab", a.theme.FooterKey.Render("Tab / Shift+Tab")),
		fmt.Sprintf("%s  Confirm / select / continue", a.theme.FooterKey.Render("Enter")),
		fmt.Sprintf("%s  Go back / blur input", a.theme.FooterKey.Render("Esc")),
		fmt.Sprintf("%s  Switch GitOps format / Helm template (Preview)", a.theme.FooterKey.Render("1 Flux  2 Argo  3 Fleet  4 HelmOp  5/t Template")),
		fmt.Sprintf("%s  Toggle CRD manifests on Helm Template tab", a.theme.FooterKey.Render("C")),
		fmt.Sprintf("%s  Edit overrides in $EDITOR (Configure)", a.theme.FooterKey.Render("e")),
		fmt.Sprintf("%s  Copy active / all YAML (Preview)", a.theme.FooterKey.Render("y / Y")),
		fmt.Sprintf("%s  Export manifests / Save defaults (Export)", a.theme.FooterKey.Render("w / Ctrl+S")),
		fmt.Sprintf("%s  Quit", a.theme.FooterKey.Render("Ctrl+C / q")),
		"",
		a.theme.Muted.Render("Press ?, Esc, or Enter to close."),
	}
	boxWidth := min(72, max(40, a.width-8))
	return a.theme.HelpBox.Width(boxWidth).Render(strings.Join(lines, "\n"))
}

func (a *App) footerHints() string {
	if a.showHelp {
		return "Esc/Enter/?: close help • Ctrl+C: quit"
	}
	switch a.screen {
	case screenHome:
		return "↑/↓ j/k: move • 1-5: quick pick • Enter: select • ?: help • q: quit"
	case screenArtifactHub:
		if a.browser.searchInput.Focused() {
			return "Type to search • Enter: focus results • Esc: clear/back • Ctrl+C: quit"
		}
		return "/: search • ↑/↓ j/k: select • Enter: open chart • o: official • v: verified • c: cncf • s: sort • n/p: page • Esc: home"
	case screenDirectSource:
		return "Tab/Shift+Tab: next • F1:HTTP F2:OCI F3:Local F4:Git • Space/←/→: workload • Enter: load • Esc: home"
	case screenConvert:
		if a.convert.picking {
			return "↑/↓ j/k: choose deployment • Enter: translate • Esc: back"
		}
		return "Tab/Shift+Tab: next • Space/←/→ Ctrl+F: source format • Enter: parse & translate • Esc: home"
	case screenConfigure:
		if a.cfg.importActive || a.cfg.knobEditing || a.cfg.pickerEditing || a.cfg.pickerQuery.Focused() {
			return "Enter: confirm • Esc: cancel"
		}
		switch a.cfg.tab {
		case cfgTabKnobs:
			return "F2/Ctrl+V: next tab • ↑/↓ j/k: select • Space/Enter: edit/toggle • r: reset • Ctrl+G: preview • Esc: back"
		case cfgTabValues:
			return "F2/Ctrl+V: next tab • k:picker u:diff d:defaults • /:filter • Enter: edit • e:$EDITOR • i:import • x:clear • Ctrl+G: preview"
		default:
			return "↑/↓ Tab: move • ←/→ Space: preset • PgUp/PgDn: versions • F2/Ctrl+V: knobs/values • Ctrl+G: preview • Esc: back"
		}
	case screenPreview:
		if a.preview.showTemplateTab {
			return "1-4:GitOps formats • Tab:file • C:toggle CRDs • r:re-render • y/Y:copy YAML • Esc:configure"
		}
		return "1:Flux 2:Argo 3:Fleet 4:HelmOp 5/t:Template • Tab:file • k:kust N:ns F:flux-kust R:secret • d:diags • y/Y:copy • w:export"
	case screenExport:
		if a.exp.bp != nil {
			return "Ctrl+T: tier • Ctrl+E: env • Tab/Ctrl+O: overwrite • Ctrl+S: save defaults • Enter: write • Esc: preview"
		}
		return "Tab/Ctrl+O: overwrite • Ctrl+P: parent kustomize • Ctrl+S: save defaults • Enter: write • Esc: preview • Ctrl+C: quit"
	case screenArch:
		if a.arch.tab == archTabLinter {
			return "F1: Designer • Tab: toggle path/tree • Enter: inspect • r: refresh • Esc: home"
		}
		return "F2: Linter/Tree • Tab/↑/↓: field • Space/←/→: cycle • Ctrl+O: overwrite • Ctrl+G/Enter: scaffold • Esc: home"
	default:
		return "?: help • Ctrl+C: quit"
	}
}

func (a *App) bodyHeight() int {
	reserved := 3 // header + footer + spacing
	if a.toast != "" {
		reserved++
	}
	return max(10, a.height-reserved)
}

func (a *App) hasFocusedInput() bool {
	switch a.screen {
	case screenArtifactHub:
		return a.browser.searchInput.Focused()
	case screenDirectSource:
		return a.direct.hasFocusedInput()
	case screenConvert:
		return a.convert.hasFocusedInput()
	case screenConfigure:
		return a.cfg.hasFocusedInput()
	case screenExport:
		return a.exp.dirInput.Focused()
	case screenArch:
		return a.arch.hasFocusedInput()
	default:
		return false
	}
}

func (a *App) applyTheme() {
	a.theme = NewTheme(a.isDark)
	a.browser.applyTheme(a.isDark)
	a.direct.applyTheme(a.isDark)
	a.convert.applyTheme(a.isDark)
	a.cfg.applyTheme(a.isDark)
	a.exp.applyTheme(a.isDark)
	a.arch.applyTheme(a.isDark)
	a.preview.refreshHighlight(a.isDark)
}

func (a *App) resizeComponents() {
	a.browser.resize(a.width, a.bodyHeight())
	a.direct.resize(a.width)
	a.convert.resize(a.width)
	a.cfg.resize(a.width, a.bodyHeight())
	a.preview.resize(a.width, a.bodyHeight())
	a.exp.resize(a.width)
	a.arch.resize(a.width, a.bodyHeight())
}

// safeText strips terminal control sequences from strings that may carry untrusted
// remote content (error messages quoting chart data) before they are rendered.
func safeText(s string) string {
	return sources.SanitizeTerminalText(s, false)
}

func safeMultilineText(s string) string {
	return sources.SanitizeTerminalText(s, true)
}

func (a *App) setToast(msg string, isErr bool) tea.Cmd {
	a.toast = safeText(msg)
	a.toastIsErr = isErr
	a.toastSeq++
	seq := a.toastSeq
	return tea.Tick(4*time.Second, func(time.Time) tea.Msg {
		return clearToastMsg{seq: seq}
	})
}

func (a *App) startLoading(text string) tea.Cmd {
	a.loading = true
	a.loadText = text
	return a.spinner.Tick
}
