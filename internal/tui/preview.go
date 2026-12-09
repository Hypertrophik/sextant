package tui

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"sextant/internal/config"
	"sextant/internal/export"
	"sextant/internal/formats"
	"sextant/internal/helmtemplate"
	"sextant/internal/ir"
	"sextant/internal/validate"
)

type helmTemplateRenderedMsg struct {
	seq      int
	cacheKey string
	res      *helmtemplate.Result
	err      error
}

var previewFormats = []ir.Format{
	ir.FormatFlux,
	ir.FormatArgo,
	ir.FormatFleetBundle,
	ir.FormatFleetHelmOp,
}

type previewState struct {
	format          ir.Format
	opts            ir.RenderOptions
	result          *ir.RenderResult
	valErrs         []validate.ValidationError
	renderErr       string
	activeFileIdx   int
	showDiagnostics bool
	showTemplateTab bool
	tplSeq          int
	tplCacheKey     string
	tplIncludeCRDs  bool
	tplFiles        []ir.GeneratedFile
	tplFileIdx      int
	tplErr          string
	vp              viewport.Model
	width           int
	height          int
}

func newPreviewState(cfg *config.Config) previewState {
	if cfg == nil {
		cfg = config.Defaults()
	}
	startFmt := ir.FormatFlux
	if parsed, err := formats.ParseFormat(cfg.DefaultFormat); err == nil {
		startFmt = parsed
	}
	vp := viewport.New()
	vp.SoftWrap = false
	return previewState{
		format: startFmt,
		opts: ir.RenderOptions{
			IncludeKustomization:  cfg.IncludeKustomization,
			IncludeNamespace:      cfg.IncludeNamespace,
			FluxGitSourceName:     cfg.FluxGitSourceName,
			ArgoProject:           cfg.ArgoProject,
			ArgoIncludeRepoSecret: cfg.ArgoIncludeRepoSecret,
			FleetGitRepoURL:       cfg.FleetGitRepoURL,
			FleetGitBranch:        cfg.FleetGitBranch,
		},
		vp:     vp,
		width:  96,
		height: 24,
	}
}

func (p *previewState) resize(width, bodyHeight int) {
	p.width = max(40, width-2)
	p.height = max(12, bodyHeight-5)
	p.vp.SetWidth(max(30, p.width-4))
	vpHeight := max(5, p.height-5)
	if !p.showTemplateTab && p.showDiagnostics && p.result != nil && len(p.result.Diagnostics) > 0 {
		vpHeight = max(4, vpHeight-min(6, len(p.result.Diagnostics)+2))
	}
	p.vp.SetHeight(vpHeight)
}

func (p *previewState) activeFiles() []ir.GeneratedFile {
	if p.showTemplateTab {
		return p.tplFiles
	}
	if p.result != nil {
		return p.result.Files
	}
	return nil
}

func (p *previewState) refreshHighlight(isDark bool) {
	files := p.activeFiles()
	if len(files) == 0 {
		p.vp.SetContent("")
		return
	}
	idx := p.activeFileIdx
	if p.showTemplateTab {
		idx = p.tplFileIdx
	}
	if idx >= len(files) {
		idx = 0
		if p.showTemplateTab {
			p.tplFileIdx = 0
		} else {
			p.activeFileIdx = 0
		}
	}
	file := files[idx]
	if strings.HasSuffix(strings.ToLower(file.Path), ".txt") {
		p.vp.SetContent(safeText(file.Content))
	} else {
		p.vp.SetContent(HighlightYAML(file.Content, isDark))
	}
	p.vp.GotoTop()
}

func (a *App) currentWorkloadKind() ir.WorkloadKind {
	if a.cfg.workloadKind != "" {
		return a.cfg.workloadKind
	}
	if a.cfg.importedSpec != nil {
		return a.cfg.importedSpec.EffectiveWorkloadKind()
	}
	return ir.WorkloadHelm
}

func (a *App) enterPreview() (tea.Model, tea.Cmd) {
	a.cfg.errMsg = ""
	a.preview.showTemplateTab = false
	a.preview.tplSeq++
	a.preview.tplCacheKey = ""
	a.preview.tplErr = ""
	if _, err := a.cfg.buildAndRenderCheck(a); err != nil {
		a.cfg.errMsg = err.Error()
		return a, nil
	}
	a.screen = screenPreview
	return a, nil
}

func (c *configureState) buildAndRenderCheck(a *App) (*ir.RenderResult, error) {
	spec, err := a.buildDeploymentSpec()
	if err != nil {
		return nil, err
	}
	a.renderPreview(spec)
	return a.preview.result, nil
}

func (a *App) renderPreview(spec *ir.DeploymentSpec) {
	a.preview.renderErr = ""
	a.preview.valErrs = nil
	adapter, err := a.deps.Registry.Get(a.preview.format)
	if err != nil {
		a.preview.renderErr = err.Error()
		a.preview.result = nil
		a.preview.refreshHighlight(a.isDark)
		return
	}
	res, err := adapter.Render(spec, a.preview.opts)
	if res != nil && len(a.cfg.parseDiags) > 0 {
		combined := make(ir.Diagnostics, 0, len(a.cfg.parseDiags)+len(res.Diagnostics))
		combined = append(combined, a.cfg.parseDiags...)
		combined = append(combined, res.Diagnostics...)
		res.Diagnostics = combined
	}
	a.preview.result = res
	if err != nil {
		a.preview.renderErr = err.Error()
		a.preview.refreshHighlight(a.isDark)
		return
	}
	a.preview.valErrs = a.deps.Validator.ValidateResult(res)
	if a.preview.activeFileIdx >= len(res.Files) {
		a.preview.activeFileIdx = 0
	}
	a.preview.resize(a.width, a.bodyHeight())
	a.preview.refreshHighlight(a.isDark)
}

func (a *App) rerenderCurrentPreview() {
	spec, err := a.buildDeploymentSpec()
	if err != nil {
		a.preview.renderErr = err.Error()
		return
	}
	a.renderPreview(spec)
}

func (a *App) triggerHelmTemplateRender(force bool) tea.Cmd {
	if a.deps.Template == nil {
		a.preview.tplErr = "Helm template renderer is not configured."
		return nil
	}
	spec, err := a.buildDeploymentSpec()
	if err != nil {
		a.preview.tplErr = err.Error()
		return nil
	}
	src := spec.Source
	// Prefer local chart on disk for previewing unpushed local charts.
	if a.cfg.meta != nil && a.cfg.meta.Source.Kind == ir.SourceLocal && a.cfg.meta.Source.LocalPath != "" {
		src = a.cfg.meta.Source
		if v := strings.TrimSpace(a.cfg.versionInput.Value()); v != "" {
			src.Version = v
		}
		if a.cfg.manifestBase != "" {
			resolved, err := formats.ResolveManifestLocalPath(a.cfg.manifestBase, src.LocalPath)
			if err != nil {
				a.preview.tplErr = err.Error()
				return nil
			}
			src.LocalPath = resolved
		}
	}
	vals, err := spec.EffectiveValues()
	if err != nil {
		a.preview.tplErr = err.Error()
		return nil
	}

	cacheKey := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%s|%v|%s",
		src.Kind, src.LocalPath, src.RepoURL, src.FullOCIURL(), src.Chart, src.Version,
		spec.EffectiveReleaseName(), spec.TargetNamespace, a.preview.tplIncludeCRDs, spec.ValuesYAML)

	if !force && cacheKey == a.preview.tplCacheKey && len(a.preview.tplFiles) > 0 && a.preview.tplErr == "" {
		a.preview.resize(a.width, a.bodyHeight())
		a.preview.refreshHighlight(a.isDark)
		return nil
	}

	a.preview.tplSeq++
	seq := a.preview.tplSeq
	a.preview.tplErr = ""
	req := helmtemplate.Request{
		ReleaseName: spec.EffectiveReleaseName(),
		Namespace:   spec.TargetNamespace,
		Source:      src,
		Values:      vals,
		IncludeCRDs: a.preview.tplIncludeCRDs,
	}
	loadCmd := a.startLoading("Rendering Helm templates...")
	renderCmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, renderErr := a.deps.Template.Render(ctx, req)
		return helmTemplateRenderedMsg{
			seq:      seq,
			cacheKey: cacheKey,
			res:      res,
			err:      renderErr,
		}
	}
	return tea.Batch(loadCmd, renderCmd)
}

func (a *App) updatePreview(msg tea.Msg) (tea.Model, tea.Cmd) {
	kp, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return a, nil
	}

	switch kp.String() {
	case "esc":
		a.loading = false
		a.loadText = ""
		a.preview.tplSeq++
		a.preview.showTemplateTab = false
		a.screen = screenConfigure
		return a, nil
	case "q":
		return a, tea.Quit
	case "1":
		a.preview.showTemplateTab = false
		a.preview.format = ir.FormatFlux
		a.preview.activeFileIdx = 0
		a.rerenderCurrentPreview()
		return a, nil
	case "2":
		a.preview.showTemplateTab = false
		a.preview.format = ir.FormatArgo
		a.preview.activeFileIdx = 0
		a.rerenderCurrentPreview()
		return a, nil
	case "3":
		a.preview.showTemplateTab = false
		a.preview.format = ir.FormatFleetBundle
		a.preview.activeFileIdx = 0
		a.rerenderCurrentPreview()
		return a, nil
	case "4":
		a.preview.showTemplateTab = false
		a.preview.format = ir.FormatFleetHelmOp
		a.preview.activeFileIdx = 0
		a.rerenderCurrentPreview()
		return a, nil
	case "5", "t":
		if a.currentWorkloadKind() == ir.WorkloadHelm {
			a.preview.showTemplateTab = true
			return a, a.triggerHelmTemplateRender(false)
		}
		return a, a.setToast("Helm Template preview is only available for Helm workloads", true)
	case "tab", "]":
		files := a.preview.activeFiles()
		if len(files) > 0 {
			if a.preview.showTemplateTab {
				a.preview.tplFileIdx = (a.preview.tplFileIdx + 1) % len(files)
			} else {
				a.preview.activeFileIdx = (a.preview.activeFileIdx + 1) % len(files)
			}
			a.preview.refreshHighlight(a.isDark)
		}
		return a, nil
	case "shift+tab", "[":
		files := a.preview.activeFiles()
		if len(files) > 0 {
			n := len(files)
			if a.preview.showTemplateTab {
				a.preview.tplFileIdx = (a.preview.tplFileIdx - 1 + n) % n
			} else {
				a.preview.activeFileIdx = (a.preview.activeFileIdx - 1 + n) % n
			}
			a.preview.refreshHighlight(a.isDark)
		}
		return a, nil
	case "C":
		if a.preview.showTemplateTab {
			a.preview.tplIncludeCRDs = !a.preview.tplIncludeCRDs
			return a, a.triggerHelmTemplateRender(true)
		}
		return a, nil
	case "r":
		if a.preview.showTemplateTab {
			return a, a.triggerHelmTemplateRender(true)
		}
		return a, nil
	case "k":
		if !a.preview.showTemplateTab {
			a.preview.opts.IncludeKustomization = !a.preview.opts.IncludeKustomization
			a.rerenderCurrentPreview()
		}
		return a, nil
	case "N":
		if !a.preview.showTemplateTab {
			a.preview.opts.IncludeNamespace = !a.preview.opts.IncludeNamespace
			a.rerenderCurrentPreview()
		}
		return a, nil
	case "l":
		if !a.preview.showTemplateTab && a.preview.format == ir.FormatFlux {
			a.preview.opts.FluxUseLegacyHelmRepo = !a.preview.opts.FluxUseLegacyHelmRepo
			a.rerenderCurrentPreview()
		}
		return a, nil
	case "F":
		if !a.preview.showTemplateTab && a.preview.format == ir.FormatFlux {
			a.preview.opts.FluxIncludeFluxKustomization = !a.preview.opts.FluxIncludeFluxKustomization
			a.preview.opts.FluxKustomizationPath = "./deploy/" + ir.ToDNS1123(a.cfg.releaseInput.Value())
			a.rerenderCurrentPreview()
		}
		return a, nil
	case "R":
		if !a.preview.showTemplateTab && a.preview.format == ir.FormatArgo {
			a.preview.opts.ArgoIncludeRepoSecret = !a.preview.opts.ArgoIncludeRepoSecret
			a.rerenderCurrentPreview()
		}
		return a, nil
	case "g":
		if !a.preview.showTemplateTab && a.preview.format == ir.FormatFleetBundle {
			a.preview.opts.FleetIncludeGitRepo = !a.preview.opts.FleetIncludeGitRepo
			a.rerenderCurrentPreview()
		}
		return a, nil
	case "V":
		if !a.preview.showTemplateTab && a.preview.format == ir.FormatFleetBundle {
			a.preview.opts.FleetSeparateValuesFile = !a.preview.opts.FleetSeparateValuesFile
			a.rerenderCurrentPreview()
		}
		return a, nil
	case "d":
		if !a.preview.showTemplateTab {
			a.preview.showDiagnostics = !a.preview.showDiagnostics
			a.preview.resize(a.width, a.bodyHeight())
		}
		return a, nil
	case "y":
		files := a.preview.activeFiles()
		if len(files) > 0 {
			idx := a.preview.activeFileIdx
			if a.preview.showTemplateTab {
				idx = a.preview.tplFileIdx
			}
			f := files[idx]
			return a, tea.Batch(a.deps.CopyToClipboard(f.Content), a.setToast("Copied "+f.Path+" to clipboard", false))
		}
		return a, nil
	case "Y":
		if a.preview.showTemplateTab {
			if len(a.preview.tplFiles) > 0 {
				return a, tea.Batch(a.deps.CopyToClipboard(a.preview.tplFiles[0].Content), a.setToast("Copied "+a.preview.tplFiles[0].Path+" to clipboard", false))
			}
			return a, nil
		}
		files := a.preview.activeFiles()
		if len(files) > 0 {
			all := export.FormatMultiDoc(files)
			return a, tea.Batch(a.deps.CopyToClipboard(all), a.setToast("Copied all generated YAML manifests to clipboard", false))
		}
		return a, nil
	case "w", "enter":
		if a.preview.showTemplateTab {
			return a, a.setToast("Switch to a GitOps format tab (1-4) to export, or press y/Y to copy rendered YAML", false)
		}
		if a.preview.renderErr == "" && a.preview.result != nil && len(a.preview.result.Files) > 0 {
			a.enterExport()
		}
		return a, nil
	}

	var cmd tea.Cmd
	a.preview.vp, cmd = a.preview.vp.Update(msg)
	return a, cmd
}

func (a *App) viewPreview() string {
	var formatTabs []string
	labels := []string{"1 Flux v2", "2 Argo CD", "3 Fleet (fleet.yaml)", "4 Fleet (HelmOp)"}
	for i, f := range previewFormats {
		if !a.preview.showTemplateTab && f == a.preview.format {
			formatTabs = append(formatTabs, a.theme.TabActive.Render(labels[i]))
		} else {
			formatTabs = append(formatTabs, a.theme.TabInactive.Render(labels[i]))
		}
	}
	if a.currentWorkloadKind() == ir.WorkloadHelm {
		tplLabel := "5 Helm Template"
		if a.preview.showTemplateTab {
			formatTabs = append(formatTabs, a.theme.TabActive.Render(tplLabel))
		} else {
			formatTabs = append(formatTabs, a.theme.TabInactive.Render(tplLabel))
		}
	}
	formatBar := strings.Join(formatTabs, " ")

	if a.preview.showTemplateTab {
		optsBar := strings.Join([]string{
			a.renderFilterPill("C", "CRDs", a.preview.tplIncludeCRDs),
			a.theme.Muted.Render("[r] Re-render   [Tab] Next file"),
		}, "  ")
		if a.preview.tplErr != "" {
			return lipgloss.JoinVertical(lipgloss.Left,
				formatBar,
				optsBar,
				a.theme.ErrorBox.Width(a.preview.width).Render("Helm template error: "+safeText(a.preview.tplErr)),
			)
		}
		var fileTabs []string
		for i, f := range a.preview.tplFiles {
			label := path.Base(f.Path)
			if f.Path == "all-manifests.yaml" || f.Path == "NOTES.txt" {
				label = f.Path
			}
			if i == a.preview.tplFileIdx {
				fileTabs = append(fileTabs, a.theme.TabActive.Render(label))
			} else {
				fileTabs = append(fileTabs, a.theme.TabInactive.Render(label))
			}
		}
		fileBar := strings.Join(fileTabs, " ")
		codePanel := a.theme.ActivePanel.Width(a.preview.width).Render(a.preview.vp.View())
		statusTxt := a.theme.BadgeInfo.Render("Rendered offline via Helm Go SDK")
		if len(a.preview.tplFiles) == 0 && !a.loading {
			statusTxt = a.theme.Muted.Render("No manifests rendered.")
		}
		return lipgloss.JoinVertical(lipgloss.Left, formatBar, optsBar, fileBar, codePanel, statusTxt)
	}

	optPills := []string{
		a.renderFilterPill("k", "Kustomize", a.preview.opts.IncludeKustomization),
		a.renderFilterPill("N", "Namespace", a.preview.opts.IncludeNamespace),
	}
	if a.preview.format == ir.FormatFlux {
		optPills = append(optPills,
			a.renderFilterPill("l", "Legacy OCI", a.preview.opts.FluxUseLegacyHelmRepo),
			a.renderFilterPill("F", "Flux Kustomization", a.preview.opts.FluxIncludeFluxKustomization),
		)
	}
	if a.preview.format == ir.FormatArgo {
		optPills = append(optPills,
			a.renderFilterPill("R", "Repo Secret", a.preview.opts.ArgoIncludeRepoSecret),
		)
	}
	if a.preview.format == ir.FormatFleetBundle {
		optPills = append(optPills,
			a.renderFilterPill("g", "GitRepo", a.preview.opts.FleetIncludeGitRepo),
			a.renderFilterPill("V", "values.yaml", a.preview.opts.FleetSeparateValuesFile),
		)
	}
	optsBar := strings.Join(optPills, "  ")

	if a.preview.renderErr != "" {
		return lipgloss.JoinVertical(lipgloss.Left,
			formatBar,
			optsBar,
			a.theme.ErrorBox.Width(a.preview.width).Render("Render error: "+safeText(a.preview.renderErr)),
		)
	}

	var fileTabs []string
	if a.preview.result != nil {
		for i, f := range a.preview.result.Files {
			if i == a.preview.activeFileIdx {
				fileTabs = append(fileTabs, a.theme.TabActive.Render(f.Path))
			} else {
				fileTabs = append(fileTabs, a.theme.TabInactive.Render(f.Path))
			}
		}
	}
	fileBar := strings.Join(fileTabs, " ")

	codePanel := a.theme.ActivePanel.Width(a.preview.width).Render(a.preview.vp.View())
	statusLine := a.renderPreviewStatusBar()

	parts := []string{formatBar, optsBar, fileBar, codePanel, statusLine}
	if a.preview.showDiagnostics && a.preview.result != nil && len(a.preview.result.Diagnostics) > 0 {
		var diagLines []string
		for _, d := range a.preview.result.Diagnostics {
			diagLines = append(diagLines, safeText(d.String()))
		}
		parts = append(parts, a.theme.Panel.Width(a.preview.width).Render(strings.Join(diagLines, "\n")))
	}
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (a *App) renderPreviewStatusBar() string {
	schemaStatus := a.theme.BadgeOK.Render("✓ Valid CRD schema")
	if len(a.preview.valErrs) > 0 {
		schemaStatus = a.theme.BadgeErr.Render(fmt.Sprintf("✗ %d schema error(s)", len(a.preview.valErrs)))
	}

	if a.preview.result == nil {
		return schemaStatus
	}

	infoN := len(a.preview.result.Diagnostics.BySeverity(ir.SeverityInfo))
	warnN := len(a.preview.result.Diagnostics.BySeverity(ir.SeverityWarning))
	lossyN := len(a.preview.result.Diagnostics.BySeverity(ir.SeverityLossy))
	errN := len(a.preview.result.Diagnostics.BySeverity(ir.SeverityError))

	diagSummary := fmt.Sprintf("Diagnostics [d]: info=%d warn=%d lossy=%d err=%d", infoN, warnN, lossyN, errN)
	return schemaStatus + "   " + a.theme.Muted.Render(diagSummary)
}
