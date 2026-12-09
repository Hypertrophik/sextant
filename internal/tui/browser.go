package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"sextant/internal/sources"
	"sextant/internal/sources/artifacthub"
)

const browserPageSize = 20

var browserSortModes = []string{"relevance", "stars", "last_updated"}

type searchDebounceMsg struct {
	seq int
}

type searchResultsMsg struct {
	seq int
	res *artifacthub.SearchResult
	err error
}

type browserState struct {
	searchInput textinput.Model
	results     *artifacthub.SearchResult
	cursor      int
	scrollTop   int
	offset      int

	official bool
	verified bool
	cncf     bool
	sortIdx  int

	searchSeq int
	errMsg    string
	listRows  int
	panelW    int
	panelH    int
}

func newBrowserState(isDark bool) browserState {
	ti := textinput.New()
	ti.Placeholder = "Search Artifact Hub Helm charts (press / to focus)..."
	ti.SetStyles(textinput.DefaultStyles(isDark))
	ti.Blur()
	return browserState{
		searchInput: ti,
		sortIdx:     1, // default stars when browsing without query
		listRows:    12,
	}
}

func (b *browserState) applyTheme(isDark bool) {
	b.searchInput.SetStyles(textinput.DefaultStyles(isDark))
}

func (b *browserState) resize(width, bodyHeight int) {
	b.panelW = max(36, width-2)
	b.panelH = max(10, bodyHeight-5)
	b.searchInput.SetWidth(max(20, width-16))
	if width >= 96 {
		b.listRows = max(5, b.panelH-4)
	} else {
		b.listRows = max(4, (b.panelH/2)-3)
	}
	b.clampScroll()
}

func (b *browserState) clampScroll() {
	if b.results == nil || len(b.results.Packages) == 0 {
		b.cursor = 0
		b.scrollTop = 0
		return
	}
	if b.cursor >= len(b.results.Packages) {
		b.cursor = len(b.results.Packages) - 1
	}
	if b.cursor < 0 {
		b.cursor = 0
	}
	if b.cursor < b.scrollTop {
		b.scrollTop = b.cursor
	}
	if b.cursor >= b.scrollTop+b.listRows {
		b.scrollTop = b.cursor - b.listRows + 1
	}
	if b.scrollTop < 0 {
		b.scrollTop = 0
	}
}

func (b *browserState) currentSort() string {
	return browserSortModes[b.sortIdx%len(browserSortModes)]
}

func (a *App) updateBrowser(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case searchDebounceMsg:
		if msg.seq != a.browser.searchSeq {
			return a, nil
		}
		a.browser.offset = 0
		return a, a.triggerBrowserSearch()

	case searchResultsMsg:
		if msg.seq != a.browser.searchSeq {
			return a, nil
		}
		a.loading = false
		a.loadText = ""
		if msg.err != nil {
			a.browser.errMsg = msg.err.Error()
			return a, nil
		}
		a.browser.errMsg = ""
		a.browser.results = msg.res
		a.browser.cursor = 0
		a.browser.scrollTop = 0
		a.browser.clampScroll()
		return a, nil

	case tea.KeyPressMsg:
		if a.browser.searchInput.Focused() {
			switch msg.String() {
			case "esc":
				a.browser.searchInput.Blur()
				return a, nil
			case "enter":
				a.browser.searchInput.Blur()
				a.browser.offset = 0
				return a, a.triggerBrowserSearch()
			}
			prevVal := a.browser.searchInput.Value()
			var cmd tea.Cmd
			a.browser.searchInput, cmd = a.browser.searchInput.Update(msg)
			if a.browser.searchInput.Value() != prevVal {
				a.browser.searchSeq++
				seq := a.browser.searchSeq
				debounceCmd := tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg {
					return searchDebounceMsg{seq: seq}
				})
				return a, tea.Batch(cmd, debounceCmd)
			}
			return a, cmd
		}

		switch msg.String() {
		case "q", "esc":
			a.screen = screenHome
			return a, nil
		case "/":
			return a, a.browser.searchInput.Focus()
		case "up", "k":
			a.browser.cursor--
			a.browser.clampScroll()
		case "down", "j":
			a.browser.cursor++
			a.browser.clampScroll()
		case "o":
			a.browser.official = !a.browser.official
			a.browser.offset = 0
			return a, a.triggerBrowserSearch()
		case "v":
			a.browser.verified = !a.browser.verified
			a.browser.offset = 0
			return a, a.triggerBrowserSearch()
		case "c":
			a.browser.cncf = !a.browser.cncf
			a.browser.offset = 0
			return a, a.triggerBrowserSearch()
		case "s":
			a.browser.sortIdx = (a.browser.sortIdx + 1) % len(browserSortModes)
			a.browser.offset = 0
			return a, a.triggerBrowserSearch()
		case "n":
			if a.browser.results != nil && a.browser.offset+browserPageSize < a.browser.results.Total {
				a.browser.offset += browserPageSize
				return a, a.triggerBrowserSearch()
			}
		case "p":
			if a.browser.offset >= browserPageSize {
				a.browser.offset -= browserPageSize
				return a, a.triggerBrowserSearch()
			}
		case "enter":
			return a.selectCurrentArtifactHubPackage()
		}
	}

	return a, nil
}

func (a *App) triggerBrowserSearch() tea.Cmd {
	if a.deps.ArtifactHub == nil {
		a.browser.errMsg = "Artifact Hub service not configured"
		return nil
	}
	a.browser.searchSeq++
	seq := a.browser.searchSeq
	opts := artifacthub.SearchOptions{
		Query:             a.browser.searchInput.Value(),
		Sort:              a.browser.currentSort(),
		Official:          a.browser.official,
		VerifiedPublisher: a.browser.verified,
		CNCF:              a.browser.cncf,
		Limit:             browserPageSize,
		Offset:            a.browser.offset,
	}

	loadCmd := a.startLoading("Searching Artifact Hub...")
	searchCmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := a.deps.ArtifactHub.Search(ctx, opts)
		return searchResultsMsg{seq: seq, res: res, err: err}
	}
	return tea.Batch(loadCmd, searchCmd)
}

func (a *App) selectCurrentArtifactHubPackage() (tea.Model, tea.Cmd) {
	if a.browser.results == nil || len(a.browser.results.Packages) == 0 {
		return a, nil
	}
	pkg := a.browser.results.Packages[a.browser.cursor]
	loadCmd := a.startLoading(fmt.Sprintf("Loading %s/%s...", pkg.RepoName, pkg.NormalizedName))
	fetchCmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		meta, err := a.deps.ArtifactHub.LoadFullChart(ctx, pkg.RepoName, pkg.NormalizedName, "")
		return chartLoadedMsg{meta: meta, err: err}
	}
	return a, tea.Batch(loadCmd, fetchCmd)
}

func (a *App) viewBrowser() string {
	searchBar := a.theme.Panel
	if a.browser.searchInput.Focused() {
		searchBar = a.theme.ActivePanel
	}
	searchBox := searchBar.Width(max(36, a.width-2)).Render("Search: " + a.browser.searchInput.View())

	pills := []string{
		a.renderFilterPill("o", "Official", a.browser.official),
		a.renderFilterPill("v", "Verified", a.browser.verified),
		a.renderFilterPill("c", "CNCF", a.browser.cncf),
		a.theme.TabActive.Render("s Sort: " + a.browser.currentSort()),
	}
	filterBar := strings.Join(pills, "  ")

	var errBanner string
	if a.browser.errMsg != "" {
		errBanner = a.theme.ErrorBox.Width(max(36, a.width-2)).Render("Error: " + safeText(a.browser.errMsg))
	}

	var panes string
	if a.width >= 96 {
		leftW := (a.width - 4) * 55 / 100
		rightW := max(30, (a.width-4)-leftW)
		left := a.renderBrowserList(leftW, a.browser.panelH)
		right := a.renderBrowserDetails(rightW, a.browser.panelH)
		panes = lipgloss.JoinHorizontal(lipgloss.Top, left, right)
	} else {
		w := max(36, a.width-2)
		h := max(6, a.browser.panelH/2)
		left := a.renderBrowserList(w, h)
		right := a.renderBrowserDetails(w, h)
		panes = lipgloss.JoinVertical(lipgloss.Left, left, right)
	}

	parts := []string{searchBox, filterBar}
	if errBanner != "" {
		parts = append(parts, errBanner)
	}
	parts = append(parts, panes)
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (a *App) renderFilterPill(key, label string, active bool) string {
	txt := fmt.Sprintf("[%s] %s", key, label)
	if active {
		return a.theme.TabActive.Render("✓ " + txt)
	}
	return a.theme.TabInactive.Render(txt)
}

func (a *App) renderBrowserList(width, height int) string {
	innerW := max(20, width-4)
	var lines []string

	if a.browser.results == nil {
		lines = append(lines, a.theme.Muted.Render("Loading charts..."))
	} else if len(a.browser.results.Packages) == 0 {
		lines = append(lines, a.theme.Muted.Render("No charts found. Press / to refine your search."))
	} else {
		page := (a.browser.offset / browserPageSize) + 1
		lines = append(lines, a.theme.Subtitle.Render(
			fmt.Sprintf("Charts (%d total, page %d)", a.browser.results.Total, page),
		))

		end := min(len(a.browser.results.Packages), a.browser.scrollTop+a.browser.listRows)
		for i := a.browser.scrollTop; i < end; i++ {
			p := a.browser.results.Packages[i]
			srcTag := "helm"
			if p.IsOCI {
				srcTag = "oci"
			}
			label := fmt.Sprintf("%s/%s  v%s  ★%d [%s]",
				sources.SanitizeTerminalText(p.RepoName, false),
				sources.SanitizeTerminalText(p.NormalizedName, false),
				sources.SanitizeTerminalText(p.Version, false),
				p.Stars, srcTag)
			label = truncateRunes(label, innerW-3)
			if i == a.browser.cursor {
				lines = append(lines, a.theme.SelectedRow.Width(innerW).Render("▸ "+label))
			} else {
				lines = append(lines, a.theme.NormalRow.Width(innerW).Render("  "+label))
			}
		}
	}

	style := a.theme.ActivePanel
	if a.browser.searchInput.Focused() {
		style = a.theme.Panel
	}
	return style.Width(width).Height(height).Render(strings.Join(lines, "\n"))
}

func (a *App) renderBrowserDetails(width, height int) string {
	innerW := max(20, width-4)
	var lines []string

	if a.browser.results == nil || len(a.browser.results.Packages) == 0 {
		lines = append(lines, a.theme.Muted.Render("Select a chart to view details."))
		return a.theme.Panel.Width(width).Height(height).Render(strings.Join(lines, "\n"))
	}

	p := a.browser.results.Packages[a.browser.cursor]
	lines = append(lines, a.theme.Title.Render(fmt.Sprintf("%s/%s",
		sources.SanitizeTerminalText(p.RepoName, false),
		sources.SanitizeTerminalText(p.NormalizedName, false))))

	var badges []string
	if p.IsOCI {
		badges = append(badges, a.theme.BadgeOCI.Render("[OCI]"))
	} else {
		badges = append(badges, a.theme.BadgeHelm.Render("[HTTP Helm]"))
	}
	if p.Official {
		badges = append(badges, a.theme.BadgeOK.Render("[Official]"))
	}
	if p.VerifiedPublisher {
		badges = append(badges, a.theme.BadgeInfo.Render("[Verified]"))
	}
	if p.CNCF {
		badges = append(badges, a.theme.BadgeInfo.Render("[CNCF]"))
	}
	if p.HasValuesSchema {
		badges = append(badges, a.theme.BadgeOK.Render("[Schema]"))
	}
	if p.Deprecated {
		badges = append(badges, a.theme.BadgeWarn.Render("[Deprecated]"))
	}
	lines = append(lines, strings.Join(badges, " "))
	lines = append(lines, "")

	lines = append(lines, fmt.Sprintf("Chart Version: %s", sources.SanitizeTerminalText(p.Version, false)))
	if p.AppVersion != "" {
		lines = append(lines, fmt.Sprintf("App Version:   %s", sources.SanitizeTerminalText(p.AppVersion, false)))
	}
	lines = append(lines, fmt.Sprintf("Stars:         %d", p.Stars))
	lines = append(lines, fmt.Sprintf("Repo URL:      %s", truncateRunes(sources.SanitizeTerminalText(p.RepoURL, false), max(12, innerW-15))))
	lines = append(lines, "")

	if p.Description != "" {
		desc := lipgloss.NewStyle().Width(innerW).Render(sources.SanitizeTerminalText(p.Description, true))
		lines = append(lines, desc, "")
	}
	lines = append(lines, a.theme.BadgeOK.Render("Press Enter to load chart versions, defaults & schema →"))

	return a.theme.Panel.Width(width).Height(height).Render(strings.Join(lines, "\n"))
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if maxLen <= 0 || len(r) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return string(r[:maxLen])
	}
	return string(r[:maxLen-3]) + "..."
}
