package tui_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"

	"sextant/internal/config"
	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/internal/sources/artifacthub"
	"sextant/internal/tui"
	"sextant/internal/validate"
)

type mockArtifactHub struct {
	searchRes *artifacthub.SearchResult
	fullChart *sources.ChartMetadata
}

func (m *mockArtifactHub) Search(context.Context, artifacthub.SearchOptions) (*artifacthub.SearchResult, error) {
	return m.searchRes, nil
}

func (m *mockArtifactHub) LoadFullChart(context.Context, string, string, string) (*sources.ChartMetadata, error) {
	return m.fullChart, nil
}

func keyPress(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "f1":
		return tea.KeyPressMsg{Code: tea.KeyF1}
	case "f2":
		return tea.KeyPressMsg{Code: tea.KeyF2}
	case "f3":
		return tea.KeyPressMsg{Code: tea.KeyF3}
	case "f4":
		return tea.KeyPressMsg{Code: tea.KeyF4}
	case "ctrl+g":
		return tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl}
	case "ctrl+v":
		return tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl}
	case "ctrl+s":
		return tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}
	case "ctrl+p":
		return tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl}
	case "ctrl+t":
		return tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl}
	case "ctrl+e":
		return tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case " ":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	default:
		r := []rune(s)
		return tea.KeyPressMsg{Code: r[0], Text: s}
	}
}

// drainCmd runs non-blocking async commands (ignoring spinner ticks and long sleep timers)
// and feeds returned messages back into the Bubble Tea model.
func drainCmd(t *testing.T, model *tui.App, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}

	ch := make(chan tea.Msg, 1)
	go func() {
		ch <- cmd()
	}()

	var msg tea.Msg
	select {
	case msg = <-ch:
	case <-time.After(150 * time.Millisecond):
		return
	}

	switch m := msg.(type) {
	case nil, spinner.TickMsg:
		return
	case tea.BatchMsg:
		for _, sub := range m {
			drainCmd(t, model, sub)
		}
	default:
		_, next := model.Update(m)
		drainCmd(t, model, next)
	}
}

func sendKey(t *testing.T, model *tui.App, k string) {
	t.Helper()
	_, cmd := model.Update(keyPress(k))
	drainCmd(t, model, cmd)
}

func sampleOCIMetadata() *sources.ChartMetadata {
	return &sources.ChartMetadata{
		PackageID:   "pkg-podinfo",
		Name:        "podinfo",
		Version:     "6.17.0",
		AppVersion:  "6.17.0",
		Description: "Podinfo Helm chart for Kubernetes",
		Source: ir.ChartSource{
			Kind:           ir.SourceOCI,
			Registry:       "ghcr.io",
			RepositoryPath: "stefanprodan/charts",
			Chart:          "podinfo",
			Version:        "6.17.0",
		},
		AvailableVersions: []sources.VersionInfo{
			{Version: "6.17.0", AppVersion: "6.17.0"},
			{Version: "6.16.0", AppVersion: "6.16.0"},
		},
		DefaultValuesYAML: "replicaCount: 1\n",
		ValuesSchemaJSON:  `{"type":"object","properties":{"replicaCount":{"type":"integer","minimum":1}}}`,
		HasValuesSchema:   true,
	}
}

func TestTUIEndToEndArtifactHubToExport(t *testing.T) {
	var copiedText string
	deps := tui.Deps{
		ArtifactHub: &mockArtifactHub{
			searchRes: &artifacthub.SearchResult{
				Total: 1,
				Packages: []artifacthub.PackageSummary{{
					PackageID:       "pkg-podinfo",
					Name:            "podinfo",
					NormalizedName:  "podinfo",
					Version:         "6.17.0",
					AppVersion:      "6.17.0",
					Description:     "Podinfo Helm chart",
					Stars:           23,
					HasValuesSchema: true,
					RepoName:        "podinfo",
					RepoURL:         "oci://ghcr.io/stefanprodan/charts",
					IsOCI:           true,
				}},
			},
			fullChart: sampleOCIMetadata(),
		},
		CopyToClipboard: func(text string) tea.Cmd {
			copiedText = text
			return nil
		},
		ConfigPath: filepath.Join(t.TempDir(), "config.yaml"),
	}

	app := tui.NewApp(deps)
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	// 1. Home -> Browse Artifact Hub
	if view := app.View().Content; !strings.Contains(view, "Browse Artifact Hub") {
		t.Fatalf("expected Home screen view, got:\n%s", view)
	}
	sendKey(t, app, "enter")

	browserView := app.View().Content
	if !strings.Contains(browserView, "podinfo/podinfo") {
		t.Fatalf("expected search results in Artifact Hub browser, got:\n%s", browserView)
	}

	// 2. Select chart -> Configure screen
	sendKey(t, app, "enter")
	cfgView := app.View().Content
	if !strings.Contains(cfgView, "Release Name") || !strings.Contains(cfgView, "values.schema.json") {
		t.Fatalf("expected Configure screen, got:\n%s", cfgView)
	}

	// 3. Continue to Preview (Flux default), switch across Argo CD, Fleet, Fleet HelmOp
	sendKey(t, app, "ctrl+g")
	fluxView := app.View().Content
	if !strings.Contains(fluxView, "ocirepository.yaml") || !strings.Contains(fluxView, "Valid CRD schema") {
		t.Fatalf("expected valid Flux v2 preview, got:\n%s", fluxView)
	}

	sendKey(t, app, "2")
	argoView := app.View().Content
	if !strings.Contains(argoView, "application.yaml") || !strings.Contains(argoView, "Valid CRD schema") {
		t.Fatalf("expected valid Argo CD preview, got:\n%s", argoView)
	}

	sendKey(t, app, "3")
	fleetView := app.View().Content
	if !strings.Contains(fleetView, "fleet.yaml") || !strings.Contains(fleetView, "Valid CRD schema") {
		t.Fatalf("expected valid Fleet bundle preview, got:\n%s", fleetView)
	}

	sendKey(t, app, "4")
	helmOpView := app.View().Content
	if !strings.Contains(helmOpView, "helmop.yaml") || !strings.Contains(helmOpView, "Valid CRD schema") {
		t.Fatalf("expected valid Fleet HelmOp preview, got:\n%s", helmOpView)
	}

	// Copy active YAML
	sendKey(t, app, "y")
	if !strings.Contains(copiedText, "kind: HelmOp") {
		t.Fatalf("expected clipboard callback with HelmOp YAML, got %q", copiedText)
	}

	// 4. Open Export screen, clear default path and enter temp dir, write files, validate on disk
	sendKey(t, app, "w")
	outDir := filepath.Join(t.TempDir(), "exported")
	// Clear prefilled dirInput by replacing via backspace or sending ctrl+u? Let's clear with backspace loop.
	for range 30 {
		app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	for _, r := range outDir {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")

	expView := app.View().Content
	if !strings.Contains(expView, "Successfully wrote") {
		t.Fatalf("expected export confirmation, got:\n%s", expView)
	}

	reports, err := validate.Default().ValidatePath(outDir)
	if err != nil {
		t.Fatalf("ValidatePath error: %v", err)
	}
	if len(reports) != 1 || len(reports[0].Errors) > 0 {
		t.Fatalf("expected valid exported helmop.yaml, got %+v", reports)
	}
}

func TestTUINarrowLayoutAndHelpOverlay(t *testing.T) {
	deps := tui.Deps{
		ArtifactHub: &mockArtifactHub{
			searchRes: &artifacthub.SearchResult{
				Total: 1,
				Packages: []artifacthub.PackageSummary{{
					Name:           "podinfo",
					NormalizedName: "podinfo",
					RepoName:       "podinfo",
					Version:        "6.17.0",
				}},
			},
		},
	}

	app := tui.NewApp(deps)
	app.Update(tea.WindowSizeMsg{Width: 72, Height: 24})
	app.Update(tea.BackgroundColorMsg{})

	// Help overlay toggle
	sendKey(t, app, "?")
	if view := app.View().Content; !strings.Contains(view, "Keyboard Shortcuts") {
		t.Fatalf("expected help overlay, got:\n%s", view)
	}
	sendKey(t, app, "esc")

	// Direct source mode switching
	sendKey(t, app, "2")
	sendKey(t, app, "f2")
	if view := app.View().Content; !strings.Contains(view, "OCI URI:") {
		t.Fatalf("expected OCI URI field in direct mode, got:\n%s", view)
	}
	sendKey(t, app, "f3")
	if view := app.View().Content; !strings.Contains(view, "Local Path:") {
		t.Fatalf("expected Local Path field in direct mode, got:\n%s", view)
	}
	sendKey(t, app, "esc")

	// Narrow Artifact Hub layout
	sendKey(t, app, "1")
	if view := app.View().Content; !strings.Contains(view, "podinfo/podinfo") {
		t.Fatalf("expected narrow Artifact Hub view to render results, got:\n%s", view)
	}
}

func TestTUIValuesSchemaValidationFeedback(t *testing.T) {
	tmp := t.TempDir()
	invalidValuesPath := filepath.Join(tmp, "invalid.yaml")
	if err := os.WriteFile(invalidValuesPath, []byte("replicaCount: 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	validValuesPath := filepath.Join(tmp, "valid.yaml")
	if err := os.WriteFile(validValuesPath, []byte("replicaCount: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	meta := sampleOCIMetadata()
	deps := tui.Deps{
		Local: func(string) (*sources.ChartMetadata, error) {
			return meta, nil
		},
	}

	app := tui.NewApp(deps)
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 34})
	sendKey(t, app, "3") // Direct Local mode
	for _, r := range "/tmp/fake" {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")

	// Switch to All Values & YAML tab (F4) and select Overrides Diff (u)
	sendKey(t, app, "f4")
	sendKey(t, app, "u")
	sendKey(t, app, "i")
	for _, r := range invalidValuesPath {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")

	if view := app.View().Content; !strings.Contains(view, "schema error") {
		t.Fatalf("expected schema validation error in Values view, got:\n%s", view)
	}

	// Import valid overrides and verify error clears
	sendKey(t, app, "i")
	for _, r := range validValuesPath {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")

	if view := app.View().Content; !strings.Contains(view, "values.schema.json") || strings.Contains(view, "Values Schema Errors:") {
		t.Fatalf("expected schema errors to clear after importing valid values, got:\n%s", view)
	}
}

func TestHighlightYAML(t *testing.T) {
	sample := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\n"
	dark := tui.HighlightYAML(sample, true)
	light := tui.HighlightYAML(sample, false)
	if !strings.Contains(dark, "ConfigMap") || !strings.Contains(light, "ConfigMap") {
		t.Fatalf("expected YAML content preserved in highlighted output")
	}
	if tui.HighlightYAML("", true) != "" {
		t.Fatalf("expected empty output for empty YAML")
	}
	injected := "key: val\x1b]52;c;SGVsbG8=\x07\n# note\x1b[2J\n"
	sanitized := tui.HighlightYAML(injected, true)
	if strings.Contains(sanitized, "\x1b]52;") || strings.Contains(sanitized, "\x1b[2J") {
		t.Fatalf("expected HighlightYAML to strip untrusted escape sequences, got %q", sanitized)
	}
	if !strings.Contains(sanitized, "key") || !strings.Contains(sanitized, "val") {
		t.Fatalf("expected HighlightYAML to preserve YAML tokens, got %q", sanitized)
	}
}

func TestTUICommonKnobsKeyPickerTogglesAndSaveConfig(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	cfg := config.Defaults()
	cfg.IngressClassName = "traefik"

	meta := &sources.ChartMetadata{
		Name:       "podinfo",
		Version:    "6.17.0",
		AppVersion: "6.17.0",
		Source: ir.ChartSource{
			Kind:           ir.SourceOCI,
			Registry:       "ghcr.io",
			RepositoryPath: "stefanprodan/charts",
			Chart:          "podinfo",
			Version:        "6.17.0",
		},
		DefaultValuesYAML: `
replicaCount: 1
ingress:
  enabled: false
  className: ""
  hosts:
    - host: chart-example.local
      paths:
        - path: /
          pathType: ImplementationSpecific
ui:
  message: ""
`,
		ValuesSchemaJSON: `{"type":"object","properties":{"replicaCount":{"type":"integer","minimum":1}}}`,
		HasValuesSchema:  true,
	}

	var copied string
	deps := tui.Deps{
		Local: func(string) (*sources.ChartMetadata, error) {
			return meta, nil
		},
		Config:     cfg,
		ConfigPath: cfgPath,
		CopyToClipboard: func(s string) tea.Cmd {
			copied = s
			return nil
		},
	}

	app := tui.NewApp(deps)
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	// Load chart via Direct Local screen
	sendKey(t, app, "3")
	for _, r := range "/tmp/podinfo" {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")

	// Open Common Knobs tab (F3)
	sendKey(t, app, "f3")
	knobsView := app.View().Content
	if !strings.Contains(knobsView, "Replica Count") || !strings.Contains(knobsView, "Ingress Enabled") {
		t.Fatalf("expected Common Knobs list, got:\n%s", knobsView)
	}

	// Knob 0 is replicaCount: edit to 3
	sendKey(t, app, "enter")
	app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	app.Update(tea.KeyPressMsg{Code: '3', Text: "3"})
	sendKey(t, app, "enter")

	// Move down to ingress.enabled and toggle true (auto-applies IngressClassName=traefik)
	sendKey(t, app, "j")
	sendKey(t, app, " ")

	// Switch to All Values -> Key Picker (F4), reset filter? No, filter for ui.message and edit
	sendKey(t, app, "f4")
	sendKey(t, app, "/")
	for _, r := range "ui.message" {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")
	sendKey(t, app, "enter")
	for _, r := range "welcome" {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")

	// Go to Preview (Flux default) and toggle Flux Kustomization (F), then copy
	sendKey(t, app, "ctrl+g")
	sendKey(t, app, "F")
	fluxView := app.View().Content
	if !strings.Contains(fluxView, "flux-kustomization.yaml") || !strings.Contains(fluxView, "Valid CRD schema") {
		t.Fatalf("expected flux-kustomization.yaml and valid schema, got:\n%s", fluxView)
	}
	sendKey(t, app, "y") // copies active file (ocirepository.yaml)
	sendKey(t, app, "Y") // copies all files including edited HelmRelease values
	if !strings.Contains(copied, "replicaCount: 3") ||
		!strings.Contains(copied, "className: traefik") ||
		!strings.Contains(copied, "message: welcome") {
		t.Fatalf("expected edited knobs and key picker overrides in generated YAML:\n%s", copied)
	}

	// Switch to Argo CD (2) and toggle Repo Secret (R)
	sendKey(t, app, "2")
	sendKey(t, app, "R")
	if view := app.View().Content; !strings.Contains(view, "repo-secret.yaml") || !strings.Contains(view, "Valid CRD schema") {
		t.Fatalf("expected Argo CD repo-secret.yaml, got:\n%s", view)
	}

	// Switch to Fleet HelmOp (4): default Fleet Target ("all") renders clusterSelector: {}
	sendKey(t, app, "4")
	sendKey(t, app, "y")
	if !strings.Contains(copied, "clusterSelector: {}") {
		t.Fatalf("expected default Fleet HelmOp target clusterSelector: {}, got:\n%s", copied)
	}

	// Export into subdir of parent containing kustomization.yaml, and save defaults (Ctrl+S)
	deployParent := filepath.Join(tmp, "deploy")
	if err := os.MkdirAll(deployParent, 0o755); err != nil {
		t.Fatal(err)
	}
	parentKust := filepath.Join(deployParent, "kustomization.yaml")
	if err := os.WriteFile(parentKust, []byte("apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sendKey(t, app, "w")
	outDir := filepath.Join(deployParent, "podinfo")
	for range 30 {
		app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	for _, r := range outDir {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")
	sendKey(t, app, "ctrl+s")

	parentRaw, err := os.ReadFile(parentKust)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(parentRaw), "- podinfo") {
		t.Fatalf("expected parent kustomization.yaml to include podinfo, got:\n%s", string(parentRaw))
	}

	savedCfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if savedCfg.DefaultFormat != "fleet-helmop" || !savedCfg.ArgoIncludeRepoSecret {
		t.Fatalf("expected saved config to persist format and ArgoRepoSecret, got: %+v", savedCfg)
	}
}

func TestTUIConvertExistingManifests(t *testing.T) {
	tmp := t.TempDir()
	fluxDir := filepath.Join(tmp, "flux-src")
	if err := os.MkdirAll(fluxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fluxDir, "ocirepository.yaml"), []byte(`apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  url: oci://ghcr.io/stefanprodan/charts/podinfo
  ref:
    tag: 6.17.0
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fluxDir, "helmrelease.yaml"), []byte(`apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  targetNamespace: podinfo
  chartRef:
    kind: OCIRepository
    name: podinfo
  install:
    createNamespace: true
  driftDetection:
    mode: enabled
  values:
    replicaCount: 4
`), 0o644); err != nil {
		t.Fatal(err)
	}

	var copied string
	app := tui.NewApp(tui.Deps{
		ConfigPath: filepath.Join(tmp, "config.yaml"),
		CopyToClipboard: func(s string) tea.Cmd {
			copied = s
			return nil
		},
	})
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	// Choose Home option 4: Translate Existing GitOps Manifests
	sendKey(t, app, "4")
	if view := app.View().Content; !strings.Contains(view, "Translate Existing GitOps Manifests") {
		t.Fatalf("expected Convert screen, got:\n%s", view)
	}
	for _, r := range fluxDir {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")

	// Flux source auto-switches to Argo CD Preview with preserved replicaCount: 4
	argoPreview := app.View().Content
	if !strings.Contains(argoPreview, "application.yaml") || !strings.Contains(argoPreview, "Valid CRD schema") {
		t.Fatalf("expected Argo CD preview from parsed Flux directory, got:\n%s", argoPreview)
	}
	sendKey(t, app, "y")
	if !strings.Contains(copied, "replicaCount: 4") || !strings.Contains(copied, "repoURL: ghcr.io/stefanprodan/charts") {
		t.Fatalf("expected preserved values and OCI repoURL in Argo CD YAML:\n%s", copied)
	}

	// Switch live to Fleet (3) and Fleet HelmOp (4) and export
	sendKey(t, app, "3")
	if view := app.View().Content; !strings.Contains(view, "fleet.yaml") || !strings.Contains(view, "Valid CRD schema") {
		t.Fatalf("expected valid Fleet bundle preview, got:\n%s", view)
	}
	sendKey(t, app, "4")
	if view := app.View().Content; !strings.Contains(view, "helmop.yaml") || !strings.Contains(view, "Valid CRD schema") {
		t.Fatalf("expected valid Fleet HelmOp preview, got:\n%s", view)
	}

	sendKey(t, app, "w")
	outDir := filepath.Join(tmp, "converted-helmop")
	for range 30 {
		app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	for _, r := range outDir {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")
	reports, err := validate.Default().ValidatePath(outDir)
	if err != nil || len(reports) != 1 || len(reports[0].Errors) > 0 {
		t.Fatalf("expected valid converted helmop.yaml on disk, got err=%v reports=%+v", err, reports)
	}
}

func TestTUIHelmTemplatePreviewTab(t *testing.T) {
	tmp := t.TempDir()
	chartDir := filepath.Join(tmp, "demo")
	if err := os.MkdirAll(filepath.Join(chartDir, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(chartDir, "crds"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte("apiVersion: v2\nname: demo\nversion: 1.0.0\nappVersion: 1.2.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "values.yaml"), []byte("replicaCount: 1\nservice:\n  port: 80\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "templates", "deploy.yaml"), []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: {{ .Release.Name }}\n  namespace: {{ .Release.Namespace }}\nspec:\n  replicas: {{ .Values.replicaCount }}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "templates", "svc.yaml"), []byte("apiVersion: v1\nkind: Service\nmetadata:\n  name: {{ .Release.Name }}\nspec:\n  ports:\n    - port: {{ .Values.service.port }}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "templates", "NOTES.txt"), []byte("Hello from {{ .Release.Name }}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "crds", "demo-crd.yaml"), []byte("apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: widgets.example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var copied string
	app := tui.NewApp(tui.Deps{
		ConfigPath: filepath.Join(tmp, "config.yaml"),
		CopyToClipboard: func(s string) tea.Cmd {
			copied = s
			return nil
		},
	})
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	// Home option 3: Local Chart -> load real chartDir from disk
	sendKey(t, app, "3")
	for _, r := range chartDir {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")

	// Edit replicaCount via Common Knobs (F3)
	sendKey(t, app, "f3")
	sendKey(t, app, "enter")
	app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	app.Update(tea.KeyPressMsg{Code: '3', Text: "3"})
	sendKey(t, app, "enter")

	// Open Preview (Ctrl+G) and switch to 5 Helm Template tab
	sendKey(t, app, "ctrl+g")
	sendKey(t, app, "5")

	tplView := app.View().Content
	if !strings.Contains(tplView, "Rendered offline via Helm Go SDK") || !strings.Contains(tplView, "all-manifests.yaml") || !strings.Contains(tplView, "NOTES.txt") {
		t.Fatalf("expected Helm Template preview view, got:\n%s", tplView)
	}

	sendKey(t, app, "y")
	if !strings.Contains(copied, "kind: Deployment") || !strings.Contains(copied, "replicas: 3") {
		t.Fatalf("expected rendered Deployment with replicas: 3 in copied YAML:\n%s", copied)
	}

	// Toggle CRDs (C) and verify CRD is included
	sendKey(t, app, "C")
	sendKey(t, app, "y")
	if !strings.Contains(copied, "widgets.example.com") {
		t.Fatalf("expected CRD widgets.example.com after toggling C:\n%s", copied)
	}

	// Copy all rendered manifests (Y) must not duplicate YAML resources
	copied = ""
	sendKey(t, app, "Y")
	if !strings.Contains(copied, "widgets.example.com") || !strings.Contains(copied, "replicas: 3") || strings.Count(copied, "kind: Deployment") != 1 {
		t.Fatalf("expected Y to copy non-duplicated combined manifests with CRD and replicas: 3:\n%s", copied)
	}
}

func TestTUINonHelmKustomizeDirectAndConvert(t *testing.T) {
	tmp := t.TempDir()
	app := tui.NewApp(tui.Deps{
		ConfigPath: filepath.Join(tmp, "config.yaml"),
	})
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	// Direct source -> F4 Git (Kustomize / YAML)
	sendKey(t, app, "2")
	sendKey(t, app, "f4")
	if view := app.View().Content; !strings.Contains(view, "Git Repo URL:") || !strings.Contains(view, "Kustomize") {
		t.Fatalf("expected Direct Git Kustomize form, got:\n%s", view)
	}

	for _, r := range "https://github.com/org/apps" {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter") // focus Path
	for _, r := range "overlays/prod" {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter") // focus Branch/Ref
	for _, r := range "main" {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter") // focus Workload row
	sendKey(t, app, "enter") // focus Submit button
	sendKey(t, app, "enter") // load Git workload -> Configure

	if view := app.View().Content; !strings.Contains(view, "[KUSTOMIZE]") || !strings.Contains(view, "Git Ref:") {
		t.Fatalf("expected Configure screen with [KUSTOMIZE] badge, got:\n%s", view)
	}

	// Preview Flux (default), Argo CD (2), Fleet (3), HelmOp (4 -> error), export Flux (1 -> w)
	sendKey(t, app, "ctrl+g")
	if view := app.View().Content; !strings.Contains(view, "flux-kustomization.yaml") || !strings.Contains(view, "Valid CRD schema") {
		t.Fatalf("expected valid Flux Kustomization preview, got:\n%s", view)
	}
	sendKey(t, app, "2")
	if view := app.View().Content; !strings.Contains(view, "application.yaml") || !strings.Contains(view, "Valid CRD schema") {
		t.Fatalf("expected valid Argo CD Kustomization preview, got:\n%s", view)
	}
	sendKey(t, app, "3")
	if view := app.View().Content; !strings.Contains(view, "fleet.yaml") || !strings.Contains(view, "Valid CRD schema") {
		t.Fatalf("expected valid Fleet Kustomization preview, got:\n%s", view)
	}
	sendKey(t, app, "4")
	if view := app.View().Content; !strings.Contains(view, "Render error:") || !strings.Contains(view, "HelmOp") {
		t.Fatalf("expected HelmOp error for non-Helm workload, got:\n%s", view)
	}

	sendKey(t, app, "1")
	sendKey(t, app, "w")
	outDir := filepath.Join(tmp, "exported-flux-kust")
	for range 30 {
		app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	for _, r := range outDir {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")

	reports, err := validate.Default().ValidatePath(outDir)
	if err != nil || len(reports) == 0 {
		t.Fatalf("expected exported Flux Kustomization manifests on disk, got err=%v reports=%+v", err, reports)
	}
	for _, rep := range reports {
		if len(rep.Errors) > 0 {
			t.Fatalf("schema validation failed on %s: %+v", rep.Path, rep.Errors)
		}
	}

	// Convert exported Flux Kustomization directory via Home -> 4
	var copied string
	convApp := tui.NewApp(tui.Deps{
		ConfigPath: filepath.Join(tmp, "config2.yaml"),
		CopyToClipboard: func(s string) tea.Cmd {
			copied = s
			return nil
		},
	})
	convApp.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	sendKey(t, convApp, "4")
	for _, r := range outDir {
		convApp.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, convApp, "enter")
	if view := convApp.View().Content; !strings.Contains(view, "application.yaml") || !strings.Contains(view, "Valid CRD schema") {
		t.Fatalf("expected Argo CD preview from converted Flux Kustomization, got:\n%s", view)
	}
	sendKey(t, convApp, "y")
	if !strings.Contains(copied, "path: overlays/prod") {
		t.Fatalf("expected path: overlays/prod in converted Argo CD Application:\n%s", copied)
	}
}

func TestTUIHelmTemplateResolvesManifestChartPathAgainstBundle(t *testing.T) {
	tmp := t.TempDir()
	bundleDir := filepath.Join(tmp, "bundle")
	chartDir := filepath.Join(bundleDir, "demo")
	if err := os.MkdirAll(filepath.Join(chartDir, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte("apiVersion: v2\nname: demo\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "templates", "cm.yaml"), []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-bundled\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	render := func(chartRef string) string {
		t.Helper()
		fleetFile := filepath.Join(bundleDir, "fleet.yaml")
		if err := os.WriteFile(fleetFile, []byte("name: demo\ndefaultNamespace: apps\nhelm:\n  releaseName: rel\n  chart: "+chartRef+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		app := tui.NewApp(tui.Deps{ConfigPath: filepath.Join(tmp, "config.yaml")})
		app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
		sendKey(t, app, "4")
		for _, r := range fleetFile {
			app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
		sendKey(t, app, "enter")
		sendKey(t, app, "ctrl+g")
		sendKey(t, app, "5")
		return app.View().Content
	}

	// Relative to the bundle, not the process working directory.
	if view := render("./demo"); !strings.Contains(view, "Rendered offline via Helm Go SDK") || strings.Contains(view, "Helm template error") {
		t.Fatalf("expected bundle-relative chart to render, got:\n%s", view)
	}
	for _, ref := range []string{"../outside", chartDir} {
		if view := render(ref); !strings.Contains(view, "stay inside") {
			t.Fatalf("expected manifest chart path %q to be rejected, got:\n%s", ref, view)
		}
	}
}

func TestTUIRepoArchitectScaffoldLintAndBlueprintExport(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "my-cluster-repo")

	app := tui.NewApp(tui.Deps{
		Local: func(string) (*sources.ChartMetadata, error) {
			return sampleOCIMetadata(), nil
		},
		ConfigPath: filepath.Join(tmp, "config.yaml"),
	})
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	// 1. Home -> 5 Repo Architect
	sendKey(t, app, "5")
	if view := app.View().Content; !strings.Contains(view, "Design & Scaffold Cluster Repository") || !strings.Contains(view, "Live Topology Preview") {
		t.Fatalf("expected Repo Architect designer view, got:\n%s", view)
	}

	// Move to Output Dir field (index 5: 5 tabs down from Format=0), replace with repoDir, scaffold with Ctrl+G
	for range 5 {
		sendKey(t, app, "tab")
	}
	for range 20 {
		app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	for _, r := range repoDir {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "ctrl+g")

	if view := app.View().Content; !strings.Contains(view, "including .sextant.yaml") {
		t.Fatalf("expected scaffold confirmation in Repo Architect view, got:\n%s", view)
	}

	// 2. Switch to F2 Repo Linter & Tree and confirm clean repo health
	sendKey(t, app, "f2")
	if view := app.View().Content; !strings.Contains(view, "No layout issues detected") || !strings.Contains(view, "Tier Reconciliation DAG") {
		t.Fatalf("expected clean lint and tier DAG in Repo Linter view, got:\n%s", view)
	}

	// 3. Go back Home -> load a chart -> Preview -> Export with blueprint placement (Ctrl+T / Ctrl+E)
	sendKey(t, app, "esc")
	sendKey(t, app, "3")
	for _, r := range "/tmp/podinfo" {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")
	sendKey(t, app, "ctrl+g")
	sendKey(t, app, "w")

	expView := app.View().Content
	if !strings.Contains(expView, "Blueprint:") || !strings.Contains(expView, "Tier [Ctrl+T]:") || !strings.Contains(expView, "all (base)") || !strings.Contains(expView, "apps/base/podinfo/helmrelease.yaml") {
		t.Fatalf("expected blueprint-aware Export screen, got:\n%s", expView)
	}

	// Cycle env from all -> dev (Ctrl+E) and export into apps/overlays/dev/podinfo
	sendKey(t, app, "ctrl+e")
	if view := app.View().Content; !strings.Contains(view, "Env [Ctrl+E]:") || !strings.Contains(view, "apps/overlays/dev/podinfo/helmrelease.yaml") {
		t.Fatalf("expected dev overlay placement after cycling Ctrl+E, got:\n%s", view)
	}
	sendKey(t, app, "enter")

	if view := app.View().Content; !strings.Contains(view, "Successfully wrote") {
		t.Fatalf("expected successful blueprint placement export, got:\n%s", view)
	}

	placedHR := filepath.Join(repoDir, "apps", "overlays", "dev", "podinfo", "helmrelease.yaml")
	if _, err := os.Stat(placedHR); err != nil {
		t.Fatalf("expected %s to exist on disk: %v", placedHR, err)
	}
	reports, err := validate.Default().ValidatePath(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, rep := range reports {
		if len(rep.Errors) > 0 {
			t.Fatalf("schema error on %s: %+v", rep.Path, rep.Errors)
		}
	}
}

func TestTUIExportSurfacesInvalidBlueprint(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "broken-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".sextant.yaml"), []byte("version: v1\nformat: flux\ntopology: bogus\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := tui.NewApp(tui.Deps{
		Local: func(string) (*sources.ChartMetadata, error) {
			return sampleOCIMetadata(), nil
		},
		ConfigPath: filepath.Join(tmp, "config.yaml"),
	})
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	sendKey(t, app, "3")
	for _, r := range "/tmp/podinfo" {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	sendKey(t, app, "enter")
	sendKey(t, app, "ctrl+g")
	sendKey(t, app, "w")

	for range 200 {
		app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	target := filepath.Join(repoDir, "apps")
	for _, r := range target {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if view := app.View().Content; !strings.Contains(view, "bogus") {
		t.Fatalf("expected the invalid blueprint error on the Export screen, got:\n%s", view)
	}
}
