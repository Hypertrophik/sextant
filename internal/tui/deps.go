package tui

import (
	"context"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"

	"sextant/internal/config"
	"sextant/internal/formats"
	"sextant/internal/helmtemplate"
	"sextant/internal/sources"
	"sextant/internal/sources/artifacthub"
	"sextant/internal/sources/helmrepo"
	"sextant/internal/sources/local"
	"sextant/internal/sources/oci"
	"sextant/internal/validate"
)

// TemplateRenderer renders Helm chart templates into Kubernetes YAML manifests offline.
type TemplateRenderer interface {
	Render(ctx context.Context, req helmtemplate.Request) (*helmtemplate.Result, error)
}

// ArtifactHubService abstracts Artifact Hub queries for TUI screens and tests.
type ArtifactHubService interface {
	Search(ctx context.Context, opts artifacthub.SearchOptions) (*artifacthub.SearchResult, error)
	LoadFullChart(ctx context.Context, repoName, pkgName, version string) (*sources.ChartMetadata, error)
}

// HelmRepoService abstracts HTTP Helm repository loading for TUI screens and tests.
type HelmRepoService interface {
	LoadChart(ctx context.Context, repoURL, chartName, version string) (*sources.ChartMetadata, error)
}

// OCIService abstracts OCI Helm registry loading for TUI screens and tests.
type OCIService interface {
	LoadChart(ctx context.Context, ociRef, version string) (*sources.ChartMetadata, error)
}

// LocalLoaderFunc loads a local Helm chart directory or .tgz archive.
type LocalLoaderFunc func(path string) (*sources.ChartMetadata, error)

// Deps bundles all external services injected into the TUI model.
type Deps struct {
	ArtifactHub     ArtifactHubService
	HelmRepo        HelmRepoService
	OCI             OCIService
	Local           LocalLoaderFunc
	Template        TemplateRenderer
	Registry        *formats.Registry
	Validator       *validate.Validator
	Config          *config.Config
	ConfigPath      string
	CopyToClipboard func(text string) tea.Cmd
}

// DefaultDeps returns production dependencies wired to real Phase 1 and Phase 2 packages.
func DefaultDeps() Deps {
	cfgPath := config.DefaultPath()
	cfg, err := config.Load(cfgPath)
	if err != nil || cfg == nil {
		cfg = config.Defaults()
	}
	hrClient := helmrepo.NewClient()
	ociClient := oci.NewClient(false)
	return Deps{
		ArtifactHub:     artifacthub.NewClient(),
		HelmRepo:        hrClient,
		OCI:             ociClient,
		Local:           local.Load,
		Template:        helmtemplate.NewRenderer(hrClient, ociClient),
		Registry:        formats.NewDefaultRegistry(),
		Validator:       validate.Default(),
		Config:          cfg,
		ConfigPath:      cfgPath,
		CopyToClipboard: defaultCopyCmd,
	}
}

func (d Deps) withDefaults() Deps {
	if d.Registry == nil {
		d.Registry = formats.NewDefaultRegistry()
	}
	if d.Validator == nil {
		d.Validator = validate.Default()
	}
	if d.Local == nil {
		d.Local = local.Load
	}
	if d.Template == nil {
		hrClient, _ := d.HelmRepo.(*helmrepo.Client)
		ociClient, _ := d.OCI.(*oci.Client)
		d.Template = helmtemplate.NewRenderer(hrClient, ociClient)
	}
	if d.Config == nil {
		d.Config = config.Defaults()
	}
	if d.CopyToClipboard == nil {
		d.CopyToClipboard = defaultCopyCmd
	}
	return d
}

// defaultCopyCmd issues OSC52 clipboard write via Bubble Tea v2 and attempts native clipboard tools if installed.
func defaultCopyCmd(text string) tea.Cmd {
	oscCmd := tea.SetClipboard(text)
	nativeCmd := func() tea.Msg {
		for _, tool := range [][]string{
			{"wl-copy"},
			{"xclip", "-selection", "clipboard"},
			{"xsel", "--clipboard", "--input"},
			{"pbcopy"},
		} {
			if path, err := exec.LookPath(tool[0]); err == nil {
				cmd := exec.Command(path, tool[1:]...)
				cmd.Stdin = strings.NewReader(text)
				_ = cmd.Run()
				break
			}
		}
		return nil
	}
	return tea.Batch(oscCmd, nativeCmd)
}
