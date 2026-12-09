package oci

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"

	"sextant/internal/ir"
	"sextant/internal/sources"
)

const (
	helmChartContentMediaType = "application/vnd.cncf.helm.chart.content.v1.tar+gzip"
	maxManifestBytes          = 4 << 20
	maxArchiveBytes           = 50 << 20
	maxTagListPages           = 50
)

// Client lists chart tags and pulls Helm chart archives from OCI registries via oras-go/v2.
type Client struct {
	PlainHTTP  bool
	HTTPClient *http.Client
}

// NewClient constructs an OCI chart loader.
func NewClient(plainHTTP bool) *Client {
	hc := &http.Client{Timeout: 30 * time.Second}
	if !plainHTTP {
		hc.CheckRedirect = sources.NoDowngradeCheckRedirect
	}
	return &Client{
		PlainHTTP:  plainHTTP,
		HTTPClient: hc,
	}
}

// ListTags returns available chart version tags sorted descending, excluding signatures and attestations.
func (c *Client) ListTags(ctx context.Context, ociRef string) ([]string, error) {
	repo, _, err := c.openRepo(ociRef)
	if err != nil {
		return nil, err
	}
	rawTags, err := registry.Tags(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("list OCI tags for %s: %w", ociRef, err)
	}

	filtered := make([]string, 0, len(rawTags))
	for _, t := range rawTags {
		if strings.HasSuffix(t, ".sig") || strings.HasSuffix(t, ".att") ||
			strings.HasSuffix(t, ".sbom") || strings.HasPrefix(t, "sha256-") {
			continue
		}
		filtered = append(filtered, t)
	}
	sources.SortVersionsDesc(filtered)
	return filtered, nil
}

// FetchChartArchive pulls and digest-verifies the raw .tgz chart layer blob for ociRef and version.
func (c *Client) FetchChartArchive(ctx context.Context, ociRef, version string) (tgzBytes []byte, resolvedVersion string, err error) {
	blobBytes, selectedVersion, _, _, err := c.fetchChartArchiveWithTags(ctx, ociRef, version)
	if err != nil {
		return nil, "", err
	}
	return blobBytes, selectedVersion, nil
}

// LoadChart pulls an OCI Helm chart manifest and chart content blob for ociRef and version.
// If version is empty, the newest SemVer tag from ListTags is selected.
func (c *Client) LoadChart(ctx context.Context, ociRef, version string) (*sources.ChartMetadata, error) {
	blobBytes, selectedVersion, tags, src, err := c.fetchChartArchiveWithTags(ctx, ociRef, version)
	if err != nil {
		return nil, err
	}

	archive, err := sources.ExtractChartArchive(bytes.NewReader(blobBytes))
	if err != nil {
		return nil, err
	}

	avail := make([]sources.VersionInfo, 0, len(tags))
	for _, t := range tags {
		avail = append(avail, sources.VersionInfo{Version: t})
	}

	ver := selectedVersion
	if ver == "" {
		ver = archive.ChartYAML.Version
	}
	src.Version = ver

	return &sources.ChartMetadata{
		Name:              archive.ChartYAML.Name,
		NormalizedName:    ir.ToDNS1123(archive.ChartYAML.Name),
		Version:           ver,
		AppVersion:        archive.ChartYAML.AppVersion,
		Description:       archive.ChartYAML.Description,
		HomeURL:           archive.ChartYAML.Home,
		ContentURL:        src.FullOCIURL() + ":" + ver,
		Keywords:          archive.ChartYAML.Keywords,
		Deprecated:        archive.ChartYAML.Deprecated,
		Source:            src,
		AvailableVersions: avail,
		DefaultValuesYAML: archive.ValuesYAML,
		ValuesSchemaJSON:  archive.ValuesSchemaJSON,
		HasValuesSchema:   archive.ValuesSchemaJSON != "",
		Readme:            archive.Readme,
	}, nil
}

func (c *Client) fetchChartArchiveWithTags(ctx context.Context, ociRef, version string) ([]byte, string, []string, ir.ChartSource, error) {
	repo, src, err := c.openRepo(ociRef)
	if err != nil {
		return nil, "", nil, ir.ChartSource{}, err
	}

	tags, tagsErr := c.ListTags(ctx, ociRef)
	selectedVersion := strings.TrimSpace(version)
	if selectedVersion == "" {
		if tagsErr != nil {
			return nil, "", nil, ir.ChartSource{}, tagsErr
		}
		if len(tags) == 0 {
			return nil, "", nil, ir.ChartSource{}, fmt.Errorf("no chart version tags found for %s", ociRef)
		}
		selectedVersion = sources.PickLatestStableVersion(tags)
	}

	// oras.FetchBytes enforces the size cap and verifies the manifest bytes against
	// the resolved descriptor digest; content.FetchAll does the same for the layer blob.
	_, manifestBytes, err := oras.FetchBytes(ctx, repo, selectedVersion, oras.FetchBytesOptions{MaxBytes: maxManifestBytes})
	if err != nil {
		return nil, "", nil, ir.ChartSource{}, fmt.Errorf("fetch OCI manifest %s:%s: %w", ociRef, selectedVersion, err)
	}

	var manifest ocispec.Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, "", nil, ir.ChartSource{}, fmt.Errorf("parse OCI manifest JSON: %w", err)
	}

	layerDesc, ok := findChartLayer(manifest.Layers)
	if !ok {
		return nil, "", nil, ir.ChartSource{}, fmt.Errorf("OCI manifest for %s:%s contains no Helm chart archive layer", ociRef, selectedVersion)
	}
	if layerDesc.Size > maxArchiveBytes {
		return nil, "", nil, ir.ChartSource{}, fmt.Errorf("OCI chart layer size %d exceeds %d bytes limit", layerDesc.Size, maxArchiveBytes)
	}
	blobBytes, err := content.FetchAll(ctx, repo, layerDesc)
	if err != nil {
		return nil, "", nil, ir.ChartSource{}, fmt.Errorf("fetch chart layer %s: %w", layerDesc.Digest, err)
	}
	return blobBytes, selectedVersion, tags, src, nil
}

func (c *Client) openRepo(ociRef string) (*remote.Repository, ir.ChartSource, error) {
	reg, repoPath, chart, err := ir.ParseOCIReference(ociRef)
	if err != nil {
		return nil, ir.ChartSource{}, err
	}
	src := ir.ChartSource{
		Kind:            ir.SourceOCI,
		Registry:        reg,
		RepositoryPath:  repoPath,
		Chart:           chart,
		InsecureSkipTLS: c.PlainHTTP,
	}
	ref := strings.TrimPrefix(src.FullOCIURL(), "oci://")
	repo, err := remote.NewRepository(ref)
	if err != nil {
		return nil, ir.ChartSource{}, fmt.Errorf("create OCI repository client for %s: %w", ref, err)
	}
	repo.PlainHTTP = c.PlainHTTP
	repo.TagListMaxPages = maxTagListPages
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
		if !c.PlainHTTP {
			httpClient.CheckRedirect = sources.NoDowngradeCheckRedirect
		}
	}
	repo.Client = &auth.Client{
		Client: httpClient,
		Cache:  auth.NewCache(),
	}
	return repo, src, nil
}

func findChartLayer(layers []ocispec.Descriptor) (ocispec.Descriptor, bool) {
	for _, l := range layers {
		if l.MediaType == helmChartContentMediaType {
			return l, true
		}
	}
	for _, l := range layers {
		if strings.Contains(l.MediaType, "gzip") || strings.Contains(l.MediaType, "tar") {
			return l, true
		}
	}
	return ocispec.Descriptor{}, false
}
