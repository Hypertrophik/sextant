package tui

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"strings"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"go.yaml.in/yaml/v3"

	"sextant/internal/config"
	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/internal/validate"
	"sextant/internal/values"
)

type cfgTab int

const (
	cfgTabSettings cfgTab = iota
	cfgTabKnobs
	cfgTabValues
)

type valuesSubMode int

const (
	valuesModePicker valuesSubMode = iota
	valuesModeOverrides
	valuesModeDefaults
)

const (
	cfgFieldRelease = iota
	cfgFieldNamespace
	cfgFieldControllerNS
	cfgFieldVersion
	cfgFieldPreset
	cfgFieldInterval
	cfgFieldAuthSecret
	cfgFieldArgoProject
	cfgFieldArgoDest
	cfgFieldFleetTarget
	cfgFieldFleetGitRepo
	cfgFieldRemoteSource // local charts only
	cfgFieldContinue     // virtual action button
)

type editorFinishedMsg struct {
	tempPath string
	err      error
}

type configureState struct {
	meta         *sources.ChartMetadata
	importedSpec *ir.DeploymentSpec
	// manifestBase is the file/dir a parsed manifest came from; manifest-relative
	// local chart paths are resolved (and confined) against it before rendering.
	manifestBase  string
	parseDiags    ir.Diagnostics
	workloadKind  ir.WorkloadKind
	kustomizeOpts *ir.KustomizeOptions
	rawYAMLOpts   *ir.RawYAMLOptions
	returnScreen  screen
	tab           cfgTab
	focusIdx      int

	releaseInput      textinput.Model
	namespaceInput    textinput.Model
	controllerInput   textinput.Model
	versionInput      textinput.Model
	intervalInput     textinput.Model
	authSecretInput   textinput.Model
	argoProjectInput  textinput.Model
	argoDestInput     textinput.Model
	fleetTargetInput  textinput.Model
	fleetGitRepoInput textinput.Model
	remoteSourceInput textinput.Model
	productionPreset  bool
	versionIdx        int

	catalog       *values.Catalog
	overridesMap  map[string]any
	overridesYAML string
	schemaErrs    []validate.ValidationError

	// Common Knobs tab state
	knobCursor    int
	knobScrollTop int
	knobEditing   bool
	knobEditInput textinput.Model

	// All Values & YAML tab state
	valuesMode      valuesSubMode
	valuesVP        viewport.Model
	pickerQuery     textinput.Model
	pickerMatches   []values.Entry
	pickerCursor    int
	pickerScrollTop int
	pickerEditing   bool
	pickerEditInput textinput.Model

	importActive bool
	importInput  textinput.Model
	errMsg       string

	width  int
	height int
}

func newConfigureState(isDark bool, cfg *config.Config) configureState {
	if cfg == nil {
		cfg = config.Defaults()
	}
	mk := func(placeholder string) textinput.Model {
		ti := textinput.New()
		ti.Placeholder = placeholder
		ti.SetStyles(textinput.DefaultStyles(isDark))
		ti.Blur()
		return ti
	}
	vp := viewport.New()
	vp.SoftWrap = true
	return configureState{
		releaseInput:      mk("my-release"),
		namespaceInput:    mk("default"),
		controllerInput:   mk("auto (flux-system / argocd / fleet-default)"),
		versionInput:      mk("chart version or SemVer range"),
		intervalInput:     mk("10m"),
		authSecretInput:   mk("optional Kubernetes Secret name"),
		argoProjectInput:  mk("default"),
		argoDestInput:     mk("https://kubernetes.default.svc or cluster name"),
		fleetTargetInput:  mk("all | cluster:name | group:name | label:k=v"),
		fleetGitRepoInput: mk("https://github.com/org/fleet-bundles"),
		remoteSourceInput: mk("oci://ghcr.io/org/chart or https://charts.example.com"),
		knobEditInput:     mk("new value"),
		pickerQuery:       mk("filter keys by path, category, or description (/)"),
		pickerEditInput:   mk("new value"),
		importInput:       mk("path/to/values.yaml"),
		productionPreset:  cfg.DefaultPreset != "minimal",
		valuesVP:          vp,
		width:             96,
		height:            24,
	}
}

func (c *configureState) allTextInputs() []*textinput.Model {
	return []*textinput.Model{
		&c.releaseInput, &c.namespaceInput, &c.controllerInput,
		&c.versionInput, &c.intervalInput, &c.authSecretInput,
		&c.argoProjectInput, &c.argoDestInput, &c.fleetTargetInput,
		&c.fleetGitRepoInput, &c.remoteSourceInput,
		&c.knobEditInput, &c.pickerQuery, &c.pickerEditInput, &c.importInput,
	}
}

func (c *configureState) applyTheme(isDark bool) {
	for _, ti := range c.allTextInputs() {
		ti.SetStyles(textinput.DefaultStyles(isDark))
	}
	c.refreshValuesViewport(isDark)
}

func (c *configureState) resize(width, bodyHeight int) {
	c.width = max(40, width-2)
	c.height = max(12, bodyHeight-5)
	inW := max(20, c.width-30)
	for _, ti := range c.allTextInputs() {
		ti.SetWidth(inW)
	}
	c.valuesVP.SetWidth(max(30, c.width-6))
	c.valuesVP.SetHeight(max(5, c.height-9))
}

func (a *App) enterConfigure(meta *sources.ChartMetadata) {
	cfg := a.deps.Config
	if cfg == nil {
		cfg = config.Defaults()
	}

	a.cfg.meta = meta
	a.cfg.importedSpec = nil
	a.cfg.manifestBase = ""
	a.cfg.parseDiags = nil
	a.cfg.workloadKind = ir.WorkloadHelm
	a.cfg.kustomizeOpts = nil
	a.cfg.rawYAMLOpts = nil
	if a.screen == screenArtifactHub || a.screen == screenDirectSource {
		a.cfg.returnScreen = a.screen
	}
	a.cfg.tab = cfgTabSettings
	a.cfg.errMsg = ""
	a.cfg.importActive = false
	a.cfg.knobEditing = false
	a.cfg.pickerEditing = false
	a.cfg.knobCursor = 0
	a.cfg.knobScrollTop = 0
	a.cfg.pickerCursor = 0
	a.cfg.pickerScrollTop = 0
	a.cfg.pickerQuery.SetValue("")
	a.cfg.overridesMap = nil
	a.cfg.overridesYAML = ""

	dnsName := ir.ToDNS1123(meta.Name)
	a.cfg.releaseInput.SetValue(dnsName)
	a.cfg.namespaceInput.SetValue(dnsName)
	a.cfg.controllerInput.SetValue("")
	a.cfg.versionInput.SetValue(meta.Version)
	interval := cfg.DefaultInterval
	if interval == "" {
		interval = "10m"
	}
	a.cfg.intervalInput.SetValue(interval)
	a.cfg.authSecretInput.SetValue("")
	a.cfg.argoProjectInput.SetValue(cfg.ArgoProject)
	a.cfg.argoDestInput.SetValue(cfg.ArgoDestination)
	a.cfg.fleetTargetInput.SetValue(cfg.FleetDefaultTarget)
	a.cfg.fleetGitRepoInput.SetValue(cfg.FleetGitRepoURL)
	a.cfg.remoteSourceInput.SetValue("")
	a.cfg.productionPreset = cfg.DefaultPreset != "minimal"
	a.cfg.versionIdx = 0
	for i, v := range meta.AvailableVersions {
		if v.Version == meta.Version {
			a.cfg.versionIdx = i
			break
		}
	}

	a.cfg.catalog = values.Inspect(meta.DefaultValuesYAML, meta.ValuesSchemaJSON)
	a.cfg.refreshPickerMatches()
	if len(a.cfg.catalog.All) > 0 {
		a.cfg.valuesMode = valuesModePicker
	} else {
		a.cfg.valuesMode = valuesModeOverrides
	}

	a.cfg.setFocus(cfgFieldRelease)
	a.cfg.revalidateValues()
	a.cfg.refreshValuesViewport(a.isDark)
	a.screen = screenConfigure
}

func (a *App) enterConfigureGitWorkload(repoURL, gitPath, gitRef string, kind ir.WorkloadKind) {
	if kind == "" {
		kind = ir.WorkloadKustomize
	}
	candidate := path.Base(strings.TrimSuffix(strings.TrimRight(repoURL, "/"), ".git"))
	if p := path.Base(path.Clean(gitPath)); p != "" && p != "." && p != "/" {
		candidate = p
	}
	meta := &sources.ChartMetadata{
		Name:    ir.ToDNS1123(candidate),
		Version: gitRef,
		Source: ir.ChartSource{
			Kind:    ir.SourceGit,
			RepoURL: repoURL,
			GitRef:  gitRef,
			GitPath: gitPath,
		},
	}
	a.enterConfigure(meta)
	a.cfg.returnScreen = screenDirectSource
	a.cfg.workloadKind = kind
	a.cfg.versionInput.SetValue(gitRef)
}

func (a *App) enterConfigureFromParsed(spec *ir.DeploymentSpec, parseDiags ir.Diagnostics) {
	cfg := a.deps.Config
	if cfg == nil {
		cfg = config.Defaults()
	}

	chartName := spec.Source.Chart
	if chartName == "" {
		chartName = spec.Name
	}
	ver := spec.Source.Version
	if spec.Source.Kind == ir.SourceGit {
		ver = spec.Source.GitRef
	}
	synthMeta := &sources.ChartMetadata{
		Name:    chartName,
		Version: ver,
		Source:  spec.Source,
	}

	a.cfg.meta = synthMeta
	a.cfg.importedSpec = spec
	a.cfg.manifestBase = strings.TrimSpace(a.convert.pathInput.Value())
	a.cfg.parseDiags = parseDiags
	a.cfg.workloadKind = spec.EffectiveWorkloadKind()
	a.cfg.kustomizeOpts = spec.Kustomize
	a.cfg.rawYAMLOpts = spec.RawYAML
	a.cfg.returnScreen = screenConvert
	a.cfg.tab = cfgTabSettings
	a.cfg.errMsg = ""
	a.cfg.importActive = false
	a.cfg.knobEditing = false
	a.cfg.pickerEditing = false
	a.cfg.knobCursor = 0
	a.cfg.knobScrollTop = 0
	a.cfg.pickerCursor = 0
	a.cfg.pickerScrollTop = 0
	a.cfg.pickerQuery.SetValue("")

	overridesMap, err := spec.EffectiveValues()
	if err != nil {
		overridesMap = spec.Values
	}
	a.cfg.overridesMap = overridesMap
	a.cfg.overridesYAML = ""
	if len(overridesMap) > 0 {
		if raw, mErr := values.MarshalOverrides(overridesMap); mErr == nil {
			a.cfg.overridesYAML = raw
		}
	}

	a.cfg.releaseInput.SetValue(ir.ToDNS1123(spec.EffectiveReleaseName()))
	a.cfg.namespaceInput.SetValue(spec.TargetNamespace)
	a.cfg.controllerInput.SetValue(spec.ControllerNamespace)
	a.cfg.versionInput.SetValue(ver)
	interval := spec.Sync.Interval
	if interval == "" {
		interval = cfg.DefaultInterval
	}
	if interval == "" {
		interval = "10m"
	}
	a.cfg.intervalInput.SetValue(interval)
	a.cfg.authSecretInput.SetValue(spec.Source.AuthSecretRef)
	a.cfg.argoProjectInput.SetValue(cfg.ArgoProject)
	if spec.DestinationServer != "" {
		a.cfg.argoDestInput.SetValue(spec.DestinationServer)
	} else if spec.DestinationClusterName != "" {
		a.cfg.argoDestInput.SetValue(spec.DestinationClusterName)
	} else {
		a.cfg.argoDestInput.SetValue(cfg.ArgoDestination)
	}
	if len(spec.Targets) == 1 && spec.Targets[0].MatchAll {
		a.cfg.fleetTargetInput.SetValue("all")
	} else if len(spec.Targets) > 0 && spec.Targets[0].ClusterName != "" {
		a.cfg.fleetTargetInput.SetValue("cluster:" + spec.Targets[0].ClusterName)
	} else if len(spec.Targets) > 0 && spec.Targets[0].ClusterGroup != "" {
		a.cfg.fleetTargetInput.SetValue("group:" + spec.Targets[0].ClusterGroup)
	} else {
		a.cfg.fleetTargetInput.SetValue(cfg.FleetDefaultTarget)
	}
	a.cfg.fleetGitRepoInput.SetValue(cfg.FleetGitRepoURL)
	a.cfg.remoteSourceInput.SetValue("")
	a.cfg.productionPreset = spec.Sync.SelfHeal || spec.Sync.Prune || spec.Sync.ServerSideApply
	a.cfg.versionIdx = 0

	a.cfg.catalog = values.Inspect(a.cfg.overridesYAML, "")
	a.cfg.refreshPickerMatches()
	a.cfg.valuesMode = valuesModeOverrides
	a.cfg.setFocus(cfgFieldRelease)
	a.cfg.revalidateValues()
	a.cfg.refreshValuesViewport(a.isDark)

	// Pick a sensible different target format from the parsed source format.
	if spec.SourceFormat == ir.FormatFlux {
		a.preview.format = ir.FormatArgo
	} else {
		a.preview.format = ir.FormatFlux
	}
	a.preview.showTemplateTab = false
	a.preview.tplCacheKey = ""
	a.preview.tplErr = ""
	a.preview.activeFileIdx = 0
	built, buildErr := a.buildDeploymentSpec()
	if buildErr == nil {
		a.renderPreview(built)
	} else {
		a.renderPreview(spec)
	}
	a.screen = screenPreview
}

func (c *configureState) fieldOrder() []int {
	order := []int{
		cfgFieldRelease,
		cfgFieldNamespace,
		cfgFieldControllerNS,
		cfgFieldVersion,
		cfgFieldPreset,
		cfgFieldInterval,
		cfgFieldAuthSecret,
		cfgFieldArgoProject,
		cfgFieldArgoDest,
		cfgFieldFleetTarget,
		cfgFieldFleetGitRepo,
	}
	if c.meta != nil && c.meta.Source.Kind == ir.SourceLocal {
		order = append(order, cfgFieldRemoteSource)
	}
	order = append(order, cfgFieldContinue)
	return order
}

func (c *configureState) setFocus(fieldID int) {
	c.focusIdx = fieldID
	for _, ti := range c.allTextInputs() {
		ti.Blur()
	}
	if ti := c.activeTextInput(); ti != nil {
		ti.Focus()
	}
}

func (c *configureState) activeTextInput() *textinput.Model {
	if c.tab != cfgTabSettings {
		return nil
	}
	switch c.focusIdx {
	case cfgFieldRelease:
		return &c.releaseInput
	case cfgFieldNamespace:
		return &c.namespaceInput
	case cfgFieldControllerNS:
		return &c.controllerInput
	case cfgFieldVersion:
		return &c.versionInput
	case cfgFieldInterval:
		return &c.intervalInput
	case cfgFieldAuthSecret:
		return &c.authSecretInput
	case cfgFieldArgoProject:
		return &c.argoProjectInput
	case cfgFieldArgoDest:
		return &c.argoDestInput
	case cfgFieldFleetTarget:
		return &c.fleetTargetInput
	case cfgFieldFleetGitRepo:
		return &c.fleetGitRepoInput
	case cfgFieldRemoteSource:
		if c.meta != nil && c.meta.Source.Kind == ir.SourceLocal {
			return &c.remoteSourceInput
		}
	}
	return nil
}

func (c *configureState) hasFocusedInput() bool {
	if c.importActive || c.knobEditing || c.pickerEditing || c.pickerQuery.Focused() {
		return true
	}
	return c.tab == cfgTabSettings && c.activeTextInput() != nil
}

func (c *configureState) syncOverridesFromMap(isDark bool) {
	if len(c.overridesMap) == 0 {
		c.overridesYAML = ""
	} else if out, err := values.MarshalOverrides(c.overridesMap); err == nil {
		c.overridesYAML = out
	}
	c.revalidateValues()
	c.refreshValuesViewport(isDark)
}

func (c *configureState) syncOverridesFromYAML(raw string, isDark bool) error {
	var parsed map[string]any
	if strings.TrimSpace(raw) != "" {
		if err := yaml.Unmarshal([]byte(raw), &parsed); err != nil {
			return err
		}
	}
	if len(parsed) == 0 {
		c.overridesMap = nil
		c.overridesYAML = ""
	} else {
		c.overridesMap = parsed
		c.overridesYAML = raw
	}
	c.revalidateValues()
	c.refreshValuesViewport(isDark)
	return nil
}

func (c *configureState) refreshPickerMatches() {
	if c.catalog == nil {
		c.pickerMatches = nil
		c.pickerCursor = 0
		c.pickerScrollTop = 0
		return
	}
	c.pickerMatches = c.catalog.Search(c.pickerQuery.Value())
	if c.pickerCursor >= len(c.pickerMatches) {
		c.pickerCursor = max(0, len(c.pickerMatches)-1)
	}
	c.clampPickerScroll()
}

func (c *configureState) visibleKnobRows() int {
	return max(5, c.height-8)
}

func (c *configureState) clampKnobScroll() {
	if c.catalog == nil || len(c.catalog.Common) == 0 {
		c.knobCursor = 0
		c.knobScrollTop = 0
		return
	}
	if c.knobCursor >= len(c.catalog.Common) {
		c.knobCursor = len(c.catalog.Common) - 1
	}
	if c.knobCursor < 0 {
		c.knobCursor = 0
	}
	rows := c.visibleKnobRows()
	if c.knobCursor < c.knobScrollTop {
		c.knobScrollTop = c.knobCursor
	}
	if c.knobCursor >= c.knobScrollTop+rows {
		c.knobScrollTop = c.knobCursor - rows + 1
	}
	if c.knobScrollTop < 0 {
		c.knobScrollTop = 0
	}
}

func (c *configureState) clampPickerScroll() {
	if len(c.pickerMatches) == 0 {
		c.pickerCursor = 0
		c.pickerScrollTop = 0
		return
	}
	if c.pickerCursor >= len(c.pickerMatches) {
		c.pickerCursor = len(c.pickerMatches) - 1
	}
	if c.pickerCursor < 0 {
		c.pickerCursor = 0
	}
	rows := max(5, c.height-10)
	if c.pickerCursor < c.pickerScrollTop {
		c.pickerScrollTop = c.pickerCursor
	}
	if c.pickerCursor >= c.pickerScrollTop+rows {
		c.pickerScrollTop = c.pickerCursor - rows + 1
	}
	if c.pickerScrollTop < 0 {
		c.pickerScrollTop = 0
	}
}

func (c *configureState) revalidateValues() {
	if c.meta == nil || strings.TrimSpace(c.meta.ValuesSchemaJSON) == "" {
		c.schemaErrs = nil
		return
	}
	var overrides map[string]any
	if strings.TrimSpace(c.overridesYAML) != "" {
		if err := yaml.Unmarshal([]byte(c.overridesYAML), &overrides); err != nil {
			c.schemaErrs = []validate.ValidationError{{File: "values.yaml", Message: err.Error()}}
			return
		}
	}
	c.schemaErrs = validate.ValidateEffectiveValues(c.meta.DefaultValuesYAML, overrides, c.meta.ValuesSchemaJSON)
}

func (c *configureState) refreshValuesViewport(isDark bool) {
	if c.meta == nil {
		c.valuesVP.SetContent("")
		return
	}
	raw := c.overridesYAML
	if c.valuesMode == valuesModeDefaults {
		raw = c.meta.DefaultValuesYAML
		if strings.TrimSpace(raw) == "" {
			raw = "# No default values.yaml available for this chart."
		}
	} else if strings.TrimSpace(raw) == "" {
		raw = "# No value overrides configured yet.\n# Switch to Common Knobs (F2), Key Picker (k), $EDITOR (e), or Import (i)."
	}
	c.valuesVP.SetContent(HighlightYAML(raw, isDark))
}

func (a *App) updateConfigure(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case editorFinishedMsg:
		defer os.Remove(msg.tempPath)
		if msg.err != nil {
			return a, a.setToast("Editor failed: "+msg.err.Error(), true)
		}
		raw, err := os.ReadFile(msg.tempPath)
		if err != nil {
			return a, a.setToast("Read edited values failed: "+err.Error(), true)
		}
		if err := a.cfg.syncOverridesFromYAML(string(raw), a.isDark); err != nil {
			return a, a.setToast("Invalid YAML in overrides: "+err.Error(), true)
		}
		a.cfg.valuesMode = valuesModeOverrides
		return a, a.setToast("Updated override values", false)

	case tea.KeyPressMsg:
		if a.cfg.importActive {
			return a.handleValuesImportKey(msg)
		}
		if a.cfg.knobEditing {
			return a.handleKnobEditKey(msg)
		}
		if a.cfg.pickerEditing {
			return a.handlePickerEditKey(msg)
		}
		if a.cfg.pickerQuery.Focused() {
			return a.handlePickerFilterKey(msg)
		}

		switch msg.String() {
		case "esc":
			switch a.cfg.returnScreen {
			case screenDirectSource:
				a.screen = screenDirectSource
			case screenConvert:
				a.screen = screenConvert
			default:
				a.screen = screenArtifactHub
			}
			return a, nil
		case "f2", "ctrl+v":
			nextTab := cfgTab((int(a.cfg.tab) + 1) % 3)
			a.switchConfigureTab(nextTab)
			return a, nil
		case "f3":
			a.switchConfigureTab(cfgTabKnobs)
			return a, nil
		case "f4":
			a.switchConfigureTab(cfgTabValues)
			return a, nil
		case "ctrl+g":
			return a.enterPreview()
		}

		switch a.cfg.tab {
		case cfgTabKnobs:
			return a.updateConfigureKnobs(msg)
		case cfgTabValues:
			return a.updateConfigureValues(msg)
		default:
			return a.updateConfigureSettings(msg)
		}
	}
	return a, nil
}

func (a *App) switchConfigureTab(tab cfgTab) {
	a.cfg.tab = tab
	a.cfg.knobEditing = false
	a.cfg.pickerEditing = false
	a.cfg.pickerQuery.Blur()
	if tab == cfgTabSettings {
		a.cfg.setFocus(cfgFieldRelease)
	} else {
		a.cfg.setFocus(-1)
	}
}

func (a *App) updateConfigureSettings(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	order := a.cfg.fieldOrder()
	curPos := 0
	for i, id := range order {
		if id == a.cfg.focusIdx {
			curPos = i
			break
		}
	}

	switch msg.String() {
	case "tab", "down":
		next := order[(curPos+1)%len(order)]
		a.cfg.setFocus(next)
		return a, nil
	case "shift+tab", "up":
		prev := order[(curPos-1+len(order))%len(order)]
		a.cfg.setFocus(prev)
		return a, nil
	case "pgup":
		if a.cfg.focusIdx == cfgFieldVersion && a.cfg.meta != nil && len(a.cfg.meta.AvailableVersions) > 0 {
			if a.cfg.versionIdx > 0 {
				a.cfg.versionIdx--
				a.cfg.versionInput.SetValue(a.cfg.meta.AvailableVersions[a.cfg.versionIdx].Version)
			}
			return a, nil
		}
	case "pgdown":
		if a.cfg.focusIdx == cfgFieldVersion && a.cfg.meta != nil && len(a.cfg.meta.AvailableVersions) > 0 {
			if a.cfg.versionIdx < len(a.cfg.meta.AvailableVersions)-1 {
				a.cfg.versionIdx++
				a.cfg.versionInput.SetValue(a.cfg.meta.AvailableVersions[a.cfg.versionIdx].Version)
			}
			return a, nil
		}
	case "enter":
		if a.cfg.focusIdx == cfgFieldContinue {
			return a.enterPreview()
		}
		if a.cfg.focusIdx == cfgFieldPreset {
			a.cfg.productionPreset = !a.cfg.productionPreset
			return a, nil
		}
		next := order[(curPos+1)%len(order)]
		a.cfg.setFocus(next)
		return a, nil
	}

	if a.cfg.focusIdx == cfgFieldPreset {
		switch msg.String() {
		case "space", " ", "left", "right", "h", "l":
			a.cfg.productionPreset = !a.cfg.productionPreset
			return a, nil
		}
	}

	if ti := a.cfg.activeTextInput(); ti != nil {
		var cmd tea.Cmd
		*ti, cmd = ti.Update(msg)
		return a, cmd
	}
	return a, nil
}

func (a *App) updateConfigureKnobs(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if a.cfg.catalog == nil || len(a.cfg.catalog.Common) == 0 {
		if msg.String() == "q" {
			return a, tea.Quit
		}
		return a, nil
	}
	knobs := a.cfg.catalog.Common

	switch msg.String() {
	case "up", "k":
		a.cfg.knobCursor--
		a.cfg.clampKnobScroll()
	case "down", "j":
		a.cfg.knobCursor++
		a.cfg.clampKnobScroll()
	case "r":
		entry := knobs[a.cfg.knobCursor]
		a.cfg.overridesMap = values.RemoveOverride(a.cfg.overridesMap, entry.Path)
		a.cfg.syncOverridesFromMap(a.isDark)
		return a, a.setToast("Reset "+entry.Path+" to chart default", false)
	case "space", " ", "left", "right":
		entry := knobs[a.cfg.knobCursor]
		if entry.Kind == values.KindBool {
			return a, a.toggleBoolEntry(entry)
		}
		if len(entry.Enum) > 0 {
			delta := 1
			if msg.String() == "left" {
				delta = -1
			}
			return a, a.cycleEnumEntry(entry, delta)
		}
	case "enter":
		entry := knobs[a.cfg.knobCursor]
		if entry.Kind == values.KindBool {
			return a, a.toggleBoolEntry(entry)
		}
		if len(entry.Enum) > 0 {
			return a, a.cycleEnumEntry(entry, 1)
		}
		cur, _ := values.CurrentValue(a.cfg.overridesMap, entry)
		a.cfg.knobEditInput.SetValue(cur)
		a.cfg.knobEditInput.CursorEnd()
		a.cfg.knobEditing = true
		return a, a.cfg.knobEditInput.Focus()
	case "q":
		return a, tea.Quit
	}
	return a, nil
}

func (a *App) toggleBoolEntry(entry values.Entry) tea.Cmd {
	cur, _ := values.CurrentValue(a.cfg.overridesMap, entry)
	nextVal := "true"
	if strings.EqualFold(cur, "true") {
		nextVal = "false"
	}
	updated, err := values.ApplyOverride(a.cfg.overridesMap, entry, nextVal)
	if err != nil {
		return a.setToast(err.Error(), true)
	}
	a.cfg.overridesMap = updated
	if nextVal == "true" && a.deps.Config != nil && a.cfg.catalog != nil {
		a.maybeApplyDefaultClasses(entry.Path)
	}
	a.cfg.syncOverridesFromMap(a.isDark)
	return nil
}

func (a *App) maybeApplyDefaultClasses(enabledPath string) {
	cfg := a.deps.Config
	if strings.HasSuffix(enabledPath, "ingress.enabled") && cfg.IngressClassName != "" {
		for _, candidate := range a.cfg.catalog.Common {
			if candidate.Path == strings.Replace(enabledPath, "ingress.enabled", "ingress.className", 1) ||
				candidate.Path == strings.Replace(enabledPath, "ingress.enabled", "ingress.ingressClassName", 1) {
				if _, already := values.CurrentValue(a.cfg.overridesMap, candidate); !already {
					if updated, err := values.ApplyOverride(a.cfg.overridesMap, candidate, cfg.IngressClassName); err == nil {
						a.cfg.overridesMap = updated
					}
				}
			}
		}
	}
	if strings.HasSuffix(enabledPath, "persistence.enabled") && cfg.StorageClassName != "" {
		for _, candidate := range a.cfg.catalog.Common {
			if candidate.Path == strings.Replace(enabledPath, "persistence.enabled", "persistence.storageClass", 1) ||
				candidate.Path == strings.Replace(enabledPath, "persistence.enabled", "persistence.storageClassName", 1) {
				if _, already := values.CurrentValue(a.cfg.overridesMap, candidate); !already {
					if updated, err := values.ApplyOverride(a.cfg.overridesMap, candidate, cfg.StorageClassName); err == nil {
						a.cfg.overridesMap = updated
					}
				}
			}
		}
	}
}

func (a *App) cycleEnumEntry(entry values.Entry, delta int) tea.Cmd {
	if len(entry.Enum) == 0 {
		return nil
	}
	cur, _ := values.CurrentValue(a.cfg.overridesMap, entry)
	idx := 0
	for i, opt := range entry.Enum {
		if opt == cur {
			idx = i
			break
		}
	}
	next := entry.Enum[(idx+delta+len(entry.Enum))%len(entry.Enum)]
	updated, err := values.ApplyOverride(a.cfg.overridesMap, entry, next)
	if err != nil {
		return a.setToast(err.Error(), true)
	}
	a.cfg.overridesMap = updated
	a.cfg.syncOverridesFromMap(a.isDark)
	return nil
}

func (a *App) handleKnobEditKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		a.cfg.knobEditing = false
		a.cfg.knobEditInput.Blur()
		return a, nil
	case "enter":
		entry := a.cfg.catalog.Common[a.cfg.knobCursor]
		updated, err := values.ApplyOverride(a.cfg.overridesMap, entry, a.cfg.knobEditInput.Value())
		if err != nil {
			return a, a.setToast(err.Error(), true)
		}
		a.cfg.knobEditing = false
		a.cfg.knobEditInput.Blur()
		a.cfg.overridesMap = updated
		a.cfg.syncOverridesFromMap(a.isDark)
		return a, a.setToast("Updated "+entry.Path, false)
	}
	var cmd tea.Cmd
	a.cfg.knobEditInput, cmd = a.cfg.knobEditInput.Update(msg)
	return a, cmd
}

func (a *App) updateConfigureValues(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "k":
		if a.cfg.valuesMode != valuesModePicker {
			a.cfg.valuesMode = valuesModePicker
			return a, nil
		}
	case "u":
		a.cfg.valuesMode = valuesModeOverrides
		a.cfg.refreshValuesViewport(a.isDark)
		return a, nil
	case "d":
		a.cfg.valuesMode = valuesModeDefaults
		a.cfg.refreshValuesViewport(a.isDark)
		return a, nil
	case "x":
		a.cfg.overridesMap = nil
		a.cfg.overridesYAML = ""
		a.cfg.revalidateValues()
		a.cfg.refreshValuesViewport(a.isDark)
		return a, a.setToast("Cleared override values", false)
	case "i":
		a.cfg.importActive = true
		a.cfg.importInput.SetValue("")
		return a, a.cfg.importInput.Focus()
	case "e":
		return a, a.openExternalEditorCmd()
	case "q":
		return a, tea.Quit
	}

	if a.cfg.valuesMode == valuesModePicker {
		return a.updateValuesPicker(msg)
	}

	var cmd tea.Cmd
	a.cfg.valuesVP, cmd = a.cfg.valuesVP.Update(msg)
	return a, cmd
}

func (a *App) updateValuesPicker(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "/":
		return a, a.cfg.pickerQuery.Focus()
	case "up", "k":
		a.cfg.pickerCursor--
		a.cfg.clampPickerScroll()
		return a, nil
	case "down", "j":
		a.cfg.pickerCursor++
		a.cfg.clampPickerScroll()
		return a, nil
	case "r":
		if len(a.cfg.pickerMatches) == 0 {
			return a, nil
		}
		entry := a.cfg.pickerMatches[a.cfg.pickerCursor]
		a.cfg.overridesMap = values.RemoveOverride(a.cfg.overridesMap, entry.Path)
		a.cfg.syncOverridesFromMap(a.isDark)
		return a, a.setToast("Reset "+entry.Path+" to chart default", false)
	case "space", " ", "enter":
		if len(a.cfg.pickerMatches) == 0 {
			return a, nil
		}
		entry := a.cfg.pickerMatches[a.cfg.pickerCursor]
		if entry.Kind == values.KindBool {
			return a, a.toggleBoolEntry(entry)
		}
		if len(entry.Enum) > 0 {
			return a, a.cycleEnumEntry(entry, 1)
		}
		if msg.String() == "enter" {
			cur, _ := values.CurrentValue(a.cfg.overridesMap, entry)
			a.cfg.pickerEditInput.SetValue(cur)
			a.cfg.pickerEditInput.CursorEnd()
			a.cfg.pickerEditing = true
			return a, a.cfg.pickerEditInput.Focus()
		}
	}
	return a, nil
}

func (a *App) handlePickerFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "enter":
		a.cfg.pickerQuery.Blur()
		return a, nil
	}
	prev := a.cfg.pickerQuery.Value()
	var cmd tea.Cmd
	a.cfg.pickerQuery, cmd = a.cfg.pickerQuery.Update(msg)
	if a.cfg.pickerQuery.Value() != prev {
		a.cfg.pickerCursor = 0
		a.cfg.pickerScrollTop = 0
		a.cfg.refreshPickerMatches()
	}
	return a, cmd
}

func (a *App) handlePickerEditKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		a.cfg.pickerEditing = false
		a.cfg.pickerEditInput.Blur()
		return a, nil
	case "enter":
		entry := a.cfg.pickerMatches[a.cfg.pickerCursor]
		updated, err := values.ApplyOverride(a.cfg.overridesMap, entry, a.cfg.pickerEditInput.Value())
		if err != nil {
			return a, a.setToast(err.Error(), true)
		}
		a.cfg.pickerEditing = false
		a.cfg.pickerEditInput.Blur()
		a.cfg.overridesMap = updated
		a.cfg.syncOverridesFromMap(a.isDark)
		return a, a.setToast("Updated "+entry.Path, false)
	}
	var cmd tea.Cmd
	a.cfg.pickerEditInput, cmd = a.cfg.pickerEditInput.Update(msg)
	return a, cmd
}

func (a *App) handleValuesImportKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		a.cfg.importActive = false
		a.cfg.importInput.Blur()
		return a, nil
	case "enter":
		path := strings.TrimSpace(a.cfg.importInput.Value())
		a.cfg.importActive = false
		a.cfg.importInput.Blur()
		if path == "" {
			return a, nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return a, a.setToast("Read values file failed: "+err.Error(), true)
		}
		var imported map[string]any
		if err := yaml.Unmarshal(raw, &imported); err != nil {
			return a, a.setToast("Parse YAML failed: "+err.Error(), true)
		}
		merged := ir.DeepMergeMaps(a.cfg.overridesMap, imported)
		outBytes, err := values.MarshalOverrides(merged)
		if err != nil {
			return a, a.setToast("Encode merged YAML failed: "+err.Error(), true)
		}
		a.cfg.overridesMap = merged
		a.cfg.overridesYAML = outBytes
		a.cfg.valuesMode = valuesModeOverrides
		a.cfg.revalidateValues()
		a.cfg.refreshValuesViewport(a.isDark)
		return a, a.setToast("Imported "+path, false)
	}
	var cmd tea.Cmd
	a.cfg.importInput, cmd = a.cfg.importInput.Update(msg)
	return a, cmd
}

func (a *App) openExternalEditorCmd() tea.Cmd {
	tmp, err := os.CreateTemp("", "sextant-values-*.yaml")
	if err != nil {
		return a.setToast("Create temp file failed: "+err.Error(), true)
	}
	content := a.cfg.overridesYAML
	if strings.TrimSpace(content) == "" {
		content = "# Add Helm override values below (YAML)\n"
	}
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return a.setToast("Write temp file failed: "+err.Error(), true)
	}
	_ = tmp.Close()

	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		for _, candidate := range []string{"nano", "vi", "vim"} {
			if _, lookErr := exec.LookPath(candidate); lookErr == nil {
				editor = candidate
				break
			}
		}
	}
	if editor == "" {
		_ = os.Remove(tmp.Name())
		return a.setToast("No $EDITOR/$VISUAL found in environment", true)
	}

	editorParts := strings.Fields(editor)
	if len(editorParts) == 0 {
		_ = os.Remove(tmp.Name())
		return a.setToast("No $EDITOR/$VISUAL found in environment", true)
	}

	tmpPath := tmp.Name()
	args := append(editorParts[1:], tmpPath)
	c := exec.Command(editorParts[0], args...)
	return tea.ExecProcess(c, func(err error) tea.Msg {
		return editorFinishedMsg{tempPath: tmpPath, err: err}
	})
}

func (a *App) buildDeploymentSpec() (*ir.DeploymentSpec, error) {
	if a.cfg.meta == nil {
		return nil, fmt.Errorf("no chart selected")
	}
	src := a.cfg.meta.Source
	ver := strings.TrimSpace(a.cfg.versionInput.Value())
	if src.Kind == ir.SourceGit {
		src.GitRef = ver
	} else if ver != "" {
		src.Version = ver
	}
	src.AuthSecretRef = strings.TrimSpace(a.cfg.authSecretInput.Value())

	if src.Kind == ir.SourceLocal {
		remote := strings.TrimSpace(a.cfg.remoteSourceInput.Value())
		if remote != "" {
			if a.cfg.workloadKind != "" && a.cfg.workloadKind != ir.WorkloadHelm {
				src = ir.ChartSource{
					Kind:          ir.SourceGit,
					RepoURL:       remote,
					GitRef:        ver,
					GitPath:       src.LocalPath,
					AuthSecretRef: src.AuthSecretRef,
				}
			} else if strings.HasPrefix(remote, "oci://") {
				reg, repoPath, chart, err := ir.ParseOCIReference(remote)
				if err != nil {
					return nil, err
				}
				src = ir.ChartSource{
					Kind:           ir.SourceOCI,
					Registry:       reg,
					RepositoryPath: repoPath,
					Chart:          chart,
					Version:        ver,
					AuthSecretRef:  src.AuthSecretRef,
				}
			} else {
				src = ir.ChartSource{
					Kind:          ir.SourceHelmRepo,
					RepoURL:       remote,
					Chart:         a.cfg.meta.Name,
					Version:       ver,
					AuthSecretRef: src.AuthSecretRef,
				}
			}
		}
	}

	fleetExpr := strings.TrimSpace(a.cfg.fleetTargetInput.Value())
	var targets []ir.TargetOverride
	if strings.EqualFold(fleetExpr, "all") {
		a.preview.opts.FleetDefaultAllClusters = true
	} else {
		a.preview.opts.FleetDefaultAllClusters = false
		var err error
		targets, err = ir.ParseFleetTarget(fleetExpr)
		if err != nil {
			return nil, err
		}
	}

	name := ir.ToDNS1123(a.cfg.releaseInput.Value())
	ns := strings.TrimSpace(a.cfg.namespaceInput.Value())
	ctrlNS := strings.TrimSpace(a.cfg.controllerInput.Value())

	syncPolicy := ir.MinimalSyncPolicy()
	if a.cfg.productionPreset {
		syncPolicy = ir.ProductionSyncPolicy()
	}
	if iv := strings.TrimSpace(a.cfg.intervalInput.Value()); iv != "" {
		syncPolicy.Interval = iv
	}

	dest := strings.TrimSpace(a.cfg.argoDestInput.Value())
	destServer := ""
	destCluster := ""
	if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") {
		destServer = dest
	} else if dest != "" {
		destCluster = dest
	}

	if proj := strings.TrimSpace(a.cfg.argoProjectInput.Value()); proj != "" {
		a.preview.opts.ArgoProject = proj
	}
	a.preview.opts.FleetGitRepoURL = strings.TrimSpace(a.cfg.fleetGitRepoInput.Value())

	if a.cfg.importedSpec != nil {
		cloned := *a.cfg.importedSpec
		cloned.Name = name
		cloned.ReleaseName = name
		cloned.WorkloadKind = a.currentWorkloadKind()
		cloned.Kustomize = a.cfg.kustomizeOpts
		cloned.RawYAML = a.cfg.rawYAMLOpts
		cloned.TargetNamespace = ns
		cloned.ControllerNamespace = ctrlNS
		cloned.Source = src
		cloned.Values = nil
		cloned.ValuesYAML = a.cfg.overridesYAML
		cloned.Sync = syncPolicy
		cloned.DestinationServer = destServer
		cloned.DestinationClusterName = destCluster
		if len(targets) > 0 || !strings.EqualFold(fleetExpr, "all") {
			cloned.Targets = targets
		}
		return &cloned, nil
	}

	return &ir.DeploymentSpec{
		Name:                   name,
		ReleaseName:            name,
		WorkloadKind:           a.currentWorkloadKind(),
		Kustomize:              a.cfg.kustomizeOpts,
		RawYAML:                a.cfg.rawYAMLOpts,
		TargetNamespace:        ns,
		ControllerNamespace:    ctrlNS,
		Source:                 src,
		ValuesYAML:             a.cfg.overridesYAML,
		Sync:                   syncPolicy,
		DestinationServer:      destServer,
		DestinationClusterName: destCluster,
		Targets:                targets,
	}, nil
}

func (a *App) viewConfigure() string {
	if a.cfg.meta == nil {
		return a.theme.Panel.Render("No chart loaded.")
	}
	m := a.cfg.meta
	srcBadge := a.theme.BadgeHelm.Render("[HTTP]")
	switch m.Source.Kind {
	case ir.SourceOCI:
		srcBadge = a.theme.BadgeOCI.Render("[OCI]")
	case ir.SourceGit:
		srcBadge = a.theme.BadgeInfo.Render("[GIT]")
	case ir.SourceLocal:
		srcBadge = a.theme.BadgeWarn.Render("[LOCAL]")
	}

	workloadBadge := ""
	switch a.currentWorkloadKind() {
	case ir.WorkloadKustomize:
		workloadBadge = " " + a.theme.BadgeInfo.Render("[KUSTOMIZE]")
	case ir.WorkloadRawYAML:
		workloadBadge = " " + a.theme.BadgeWarn.Render("[RAW YAML]")
	}

	schemaBadge := ""
	if a.currentWorkloadKind() == ir.WorkloadHelm {
		schemaBadge = " " + a.theme.Muted.Render("[No values.schema.json]")
		if m.HasValuesSchema || m.ValuesSchemaJSON != "" {
			if len(a.cfg.schemaErrs) > 0 {
				schemaBadge = " " + a.theme.BadgeErr.Render(fmt.Sprintf("[✗ %d schema error(s)]", len(a.cfg.schemaErrs)))
			} else {
				schemaBadge = " " + a.theme.BadgeOK.Render("[✓ values.schema.json]")
			}
		}
	}

	verPart := ""
	if m.Version != "" {
		verPart = " v" + sources.SanitizeTerminalText(m.Version, false)
	}
	headerLine := fmt.Sprintf("%s %s%s%s%s",
		a.theme.Title.Render(sources.SanitizeTerminalText(m.Name, false)),
		srcBadge,
		workloadBadge,
		verPart,
		schemaBadge)
	if m.AppVersion != "" {
		headerLine += "  " + a.theme.Muted.Render("app "+sources.SanitizeTerminalText(m.AppVersion, false))
	}

	settingsTab := a.theme.TabInactive.Render("Settings")
	knobsLabel := "Common Knobs"
	if a.cfg.catalog != nil && len(a.cfg.catalog.Common) > 0 {
		knobsLabel = fmt.Sprintf("Common Knobs (%d)", len(a.cfg.catalog.Common))
	}
	knobsTab := a.theme.TabInactive.Render(knobsLabel)
	valuesTab := a.theme.TabInactive.Render("All Values & YAML")
	switch a.cfg.tab {
	case cfgTabSettings:
		settingsTab = a.theme.TabActive.Render("Settings")
	case cfgTabKnobs:
		knobsTab = a.theme.TabActive.Render(knobsLabel)
	case cfgTabValues:
		valuesTab = a.theme.TabActive.Render("All Values & YAML")
	}
	tabBar := settingsTab + "  " + knobsTab + "  " + valuesTab + "  " + a.theme.Muted.Render("(F2/Ctrl+V)")

	var body string
	switch a.cfg.tab {
	case cfgTabSettings:
		body = a.viewConfigureSettings()
	case cfgTabKnobs:
		body = a.viewConfigureKnobs()
	case cfgTabValues:
		body = a.viewConfigureValues()
	}

	parts := []string{headerLine, tabBar, body}
	if a.cfg.errMsg != "" {
		parts = append(parts, a.theme.ErrorBox.Width(a.cfg.width).Render(safeText(a.cfg.errMsg)))
	}
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (a *App) viewConfigureSettings() string {
	row := func(id int, label, content string) string {
		marker := "  "
		if a.cfg.focusIdx == id {
			marker = "▸ "
		}
		return fmt.Sprintf("%s%-21s %s", marker, label+":", content)
	}

	presetLabel := "[ minimal ]  (Space/←/→)"
	if a.cfg.productionPreset {
		presetLabel = "[ production ] (CreateNamespace, Prune, SelfHeal, SSA)"
	}

	verLabel := "Chart Version"
	if a.cfg.meta.Source.Kind == ir.SourceGit {
		verLabel = "Git Ref"
	}
	verHint := a.cfg.versionInput.View()
	if n := len(a.cfg.meta.AvailableVersions); n > 1 {
		verHint += "  " + a.theme.Muted.Render(fmt.Sprintf("(PgUp/PgDn: %d versions)", n))
	}

	lines := []string{
		row(cfgFieldRelease, "Release Name", a.cfg.releaseInput.View()),
		row(cfgFieldNamespace, "Target Namespace", a.cfg.namespaceInput.View()),
		row(cfgFieldControllerNS, "Controller Namespace", a.cfg.controllerInput.View()),
		row(cfgFieldVersion, verLabel, verHint),
		row(cfgFieldPreset, "Sync Preset", presetLabel),
		row(cfgFieldInterval, "Interval", a.cfg.intervalInput.View()),
		row(cfgFieldAuthSecret, "Auth Secret Ref", a.cfg.authSecretInput.View()),
		row(cfgFieldArgoProject, "Argo Project", a.cfg.argoProjectInput.View()),
		row(cfgFieldArgoDest, "Argo Destination", a.cfg.argoDestInput.View()),
		row(cfgFieldFleetTarget, "Fleet Target", a.cfg.fleetTargetInput.View()),
		row(cfgFieldFleetGitRepo, "Fleet GitRepo URL", a.cfg.fleetGitRepoInput.View()),
	}
	if a.cfg.meta.Source.Kind == ir.SourceLocal {
		remoteLabel := "Remote GitOps Source"
		if a.currentWorkloadKind() != ir.WorkloadHelm {
			remoteLabel = "Remote Git Repo"
		}
		lines = append(lines, row(cfgFieldRemoteSource, remoteLabel, a.cfg.remoteSourceInput.View()))
	}
	lines = append(lines, "")

	btn := "[ Continue to Format Preview (Ctrl+G) → ]"
	if a.cfg.focusIdx == cfgFieldContinue {
		lines = append(lines, a.theme.TabActive.Render(btn))
	} else {
		lines = append(lines, a.theme.TabInactive.Render(btn))
	}

	return a.theme.ActivePanel.Width(a.cfg.width).Render(strings.Join(lines, "\n"))
}

func (a *App) viewConfigureKnobs() string {
	if a.cfg.catalog == nil || len(a.cfg.catalog.Common) == 0 {
		msg := strings.Join([]string{
			a.theme.Muted.Render("No standard deploy knobs (replicaCount, ingress, service, persistence, resources) detected in this chart's default values."),
			"",
			a.theme.BadgeInfo.Render("Press F2 for All Values & YAML / $EDITOR."),
		}, "\n")
		return a.theme.ActivePanel.Width(a.cfg.width).Render(msg)
	}

	knobs := a.cfg.catalog.Common
	rows := a.cfg.visibleKnobRows()
	end := min(len(knobs), a.cfg.knobScrollTop+rows)
	innerW := max(30, a.cfg.width-6)

	var lines []string
	lastCategory := ""
	for i := a.cfg.knobScrollTop; i < end; i++ {
		e := knobs[i]
		if e.Category != lastCategory {
			lines = append(lines, a.theme.Subtitle.Render(e.Category))
			lastCategory = e.Category
		}
		cur, overridden := values.CurrentValue(a.cfg.overridesMap, e)
		if cur == "" {
			cur = `""`
		}
		valRender := a.theme.Muted.Render(truncateRunes(sources.SanitizeTerminalText(cur, false), 32))
		if overridden {
			valRender = a.theme.BadgeOK.Render(truncateRunes(sources.SanitizeTerminalText(cur, false), 32) + " *")
		}
		rowText := fmt.Sprintf("%-26s %-34s %s",
			truncateRunes(sources.SanitizeTerminalText(e.Label, false), 26),
			truncateRunes(e.Path, 34),
			valRender,
		)
		if i == a.cfg.knobCursor {
			lines = append(lines, a.theme.SelectedRow.Width(innerW).Render("▸ "+rowText))
		} else {
			lines = append(lines, a.theme.NormalRow.Width(innerW).Render("  "+rowText))
		}
	}

	selected := knobs[a.cfg.knobCursor]
	lines = append(lines, "")
	if a.cfg.knobEditing {
		lines = append(lines, fmt.Sprintf("Edit %s: %s", a.theme.Title.Render(selected.Path), a.cfg.knobEditInput.View()))
	} else {
		desc := sources.SanitizeTerminalText(selected.Description, false)
		if desc == "" {
			desc = fmt.Sprintf("Key: %s (type: %s, default: %s)", selected.Path, selected.Kind, selected.DefaultText)
		}
		lines = append(lines, a.theme.Muted.Render(truncateRunes(desc, innerW)))
	}
	if errLine := a.renderValuesSchemaErrLine(); errLine != "" {
		lines = append(lines, errLine)
	}

	return a.theme.ActivePanel.Width(a.cfg.width).Render(strings.Join(lines, "\n"))
}

func (a *App) viewConfigureValues() string {
	modePicker := a.theme.TabInactive.Render("[k] Key Picker")
	modeOverrides := a.theme.TabInactive.Render("[u] Overrides Diff")
	modeDefaults := a.theme.TabInactive.Render("[d] Chart Defaults")
	switch a.cfg.valuesMode {
	case valuesModePicker:
		modePicker = a.theme.TabActive.Render("[k] Key Picker")
	case valuesModeOverrides:
		modeOverrides = a.theme.TabActive.Render("[u] Overrides Diff")
	case valuesModeDefaults:
		modeDefaults = a.theme.TabActive.Render("[d] Chart Defaults")
	}

	controls := fmt.Sprintf("%s  %s  %s   %s  %s  %s",
		modePicker, modeOverrides, modeDefaults,
		a.theme.FooterKey.Render("[e] $EDITOR"),
		a.theme.FooterKey.Render("[i] Import"),
		a.theme.FooterKey.Render("[x] Clear"),
	)

	var lines []string
	lines = append(lines, controls)
	if a.cfg.importActive {
		lines = append(lines, "Import values file: "+a.cfg.importInput.View())
	}
	if errLine := a.renderValuesSchemaErrLine(); errLine != "" {
		lines = append(lines, errLine)
	}

	if a.cfg.valuesMode == valuesModePicker {
		lines = append(lines, "Filter (/): "+a.cfg.pickerQuery.View())
		innerW := max(30, a.cfg.width-6)
		if len(a.cfg.pickerMatches) == 0 {
			lines = append(lines, a.theme.Muted.Render("No matching keys in chart defaults. Use [e] $EDITOR to add custom keys."))
		} else {
			rows := max(5, a.cfg.height-10)
			end := min(len(a.cfg.pickerMatches), a.cfg.pickerScrollTop+rows)
			for i := a.cfg.pickerScrollTop; i < end; i++ {
				e := a.cfg.pickerMatches[i]
				cur, overridden := values.CurrentValue(a.cfg.overridesMap, e)
				if cur == "" {
					cur = `""`
				}
				valTxt := truncateRunes(sources.SanitizeTerminalText(cur, false), 28)
				if overridden {
					valTxt = a.theme.BadgeOK.Render(valTxt + " *")
				} else {
					valTxt = a.theme.Muted.Render(valTxt)
				}
				entryLine := fmt.Sprintf("%-42s %s", truncateRunes(e.Path, 42), valTxt)
				if i == a.cfg.pickerCursor {
					lines = append(lines, a.theme.SelectedRow.Width(innerW).Render("▸ "+entryLine))
				} else {
					lines = append(lines, a.theme.NormalRow.Width(innerW).Render("  "+entryLine))
				}
			}
			sel := a.cfg.pickerMatches[a.cfg.pickerCursor]
			if a.cfg.pickerEditing {
				lines = append(lines, fmt.Sprintf("Edit %s: %s", a.theme.Title.Render(sel.Path), a.cfg.pickerEditInput.View()))
			} else if sel.Description != "" {
				lines = append(lines, a.theme.Muted.Render(truncateRunes(sources.SanitizeTerminalText(sel.Description, false), innerW)))
			}
		}
		return a.theme.ActivePanel.Width(a.cfg.width).Render(strings.Join(lines, "\n"))
	}

	lines = append(lines, a.cfg.valuesVP.View())
	return a.theme.ActivePanel.Width(a.cfg.width).Render(strings.Join(lines, "\n"))
}

func (a *App) renderValuesSchemaErrLine() string {
	if len(a.cfg.schemaErrs) == 0 {
		return ""
	}
	var errMsgs []string
	for _, ve := range a.cfg.schemaErrs[:min(3, len(a.cfg.schemaErrs))] {
		errMsgs = append(errMsgs, ve.String())
	}
	return a.theme.BadgeErr.Render("Values Schema Errors: " + strings.Join(errMsgs, "; "))
}
