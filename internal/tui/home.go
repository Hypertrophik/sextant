package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
)

type homeOption struct {
	title string
	desc  string
}

type homeState struct {
	cursor  int
	options []homeOption
}

func newHomeState() homeState {
	return homeState{
		options: []homeOption{
			{
				title: "Browse Artifact Hub",
				desc:  "Search public Helm charts, inspect versions, defaults, and values schemas",
			},
			{
				title: "From Helm Repo URL or OCI Registry",
				desc:  "Load a chart directly from an HTTP/S index.yaml repository or oci:// registry",
			},
			{
				title: "From Local Chart Directory or .tgz",
				desc:  "Inspect a local chart and specify remote GitOps coordinates for export",
			},
			{
				title: "Translate Existing GitOps Manifests",
				desc:  "Convert existing Flux v2, Argo CD, or Rancher Fleet manifests across formats",
			},
			{
				title: "Architect Cluster Repository Layout",
				desc:  "Design & scaffold a tiered multi-cluster GitOps repo (.sextant.yaml) or lint an existing repo",
			},
		},
	}
}

func (a *App) updateHome(msg tea.Msg) (tea.Model, tea.Cmd) {
	kp, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return a, nil
	}

	switch kp.String() {
	case "q", "esc":
		return a, tea.Quit
	case "up", "k":
		if a.home.cursor > 0 {
			a.home.cursor--
		}
	case "down", "j":
		if a.home.cursor < len(a.home.options)-1 {
			a.home.cursor++
		}
	case "1":
		a.home.cursor = 0
		return a.activateHomeChoice()
	case "2":
		a.home.cursor = 1
		return a.activateHomeChoice()
	case "3":
		a.home.cursor = 2
		return a.activateHomeChoice()
	case "4":
		a.home.cursor = 3
		return a.activateHomeChoice()
	case "5":
		a.home.cursor = 4
		return a.activateHomeChoice()
	case "enter":
		return a.activateHomeChoice()
	}
	return a, nil
}

func (a *App) activateHomeChoice() (tea.Model, tea.Cmd) {
	switch a.home.cursor {
	case 0:
		a.screen = screenArtifactHub
		a.browser.errMsg = ""
		if a.browser.results == nil {
			return a, a.triggerBrowserSearch()
		}
		return a, nil
	case 1:
		a.screen = screenDirectSource
		a.direct.setMode(directHTTP)
		return a, nil
	case 2:
		a.screen = screenDirectSource
		a.direct.setMode(directLocal)
		return a, nil
	case 3:
		a.screen = screenConvert
		a.convert.reset()
		return a, nil
	case 4:
		a.screen = screenArch
		a.arch.enter()
		return a, nil
	}
	return a, nil
}

func (a *App) viewHome() string {
	boxWidth := min(88, max(40, a.width-4))
	var lines []string
	lines = append(lines,
		a.theme.Title.Render("Translate Helm charts into Flux v2, Argo CD, and Rancher Fleet"),
		a.theme.Muted.Render("Choose a chart source to get started:"),
		"",
	)

	for i, opt := range a.home.options {
		prefix := fmt.Sprintf("[%d] ", i+1)
		title := prefix + opt.title
		if i == a.home.cursor {
			lines = append(lines, a.theme.SelectedRow.Width(boxWidth-6).Render("▸ "+title))
		} else {
			lines = append(lines, a.theme.NormalRow.Width(boxWidth-6).Render("  "+title))
		}
		lines = append(lines, a.theme.Muted.Render("      "+opt.desc))
		lines = append(lines, "")
	}

	return a.theme.ActivePanel.Width(boxWidth).Render(strings.Join(lines, "\n"))
}
