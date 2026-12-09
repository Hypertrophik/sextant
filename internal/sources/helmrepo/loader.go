package helmrepo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/internal/sources/cache"
)

const (
	defaultUserAgent = "sextant/0.2"
	defaultCacheTTL  = 5 * time.Minute
	maxIndexBytes    = 50 << 20
)

// Client loads Helm charts and index metadata from standard HTTP/S Helm repositories.
type Client struct {
	httpClient *http.Client
	cache      *cache.Cache
	userAgent  string
}

// Option customizes a helmrepo Client.
type Option func(*Client)

// WithHTTPClient injects a custom http.Client.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithCache overrides the response cache (pass nil to disable caching).
func WithCache(ch *cache.Cache) Option {
	return func(c *Client) {
		c.cache = ch
	}
}

// NewClient constructs a Helm repository loader client.
func NewClient(opts ...Option) *Client {
	c := &Client{
		httpClient: &http.Client{
			Timeout:       20 * time.Second,
			CheckRedirect: sources.NoDowngradeCheckRedirect,
		},
		cache:     cache.New(defaultCacheTTL, cache.DefaultDiskDir("helmrepo")),
		userAgent: defaultUserAgent,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Index represents a Helm repository index.yaml file.
type Index struct {
	APIVersion string                  `yaml:"apiVersion"`
	Entries    map[string][]IndexEntry `yaml:"entries"`
}

// IndexEntry describes one chart version entry inside index.yaml.
type IndexEntry struct {
	Name        string    `yaml:"name"`
	Version     string    `yaml:"version"`
	AppVersion  string    `yaml:"appVersion"`
	Description string    `yaml:"description"`
	Home        string    `yaml:"home"`
	Keywords    []string  `yaml:"keywords"`
	Deprecated  bool      `yaml:"deprecated"`
	URLs        []string  `yaml:"urls"`
	Digest      string    `yaml:"digest"`
	Created     time.Time `yaml:"created"`
}

// ChartSummary summarizes the newest entry for one chart in a repository index.
type ChartSummary struct {
	Name        string
	Version     string
	AppVersion  string
	Description string
	Deprecated  bool
}

// FetchIndex downloads and parses <repoURL>/index.yaml.
func (c *Client) FetchIndex(ctx context.Context, repoURL string) (*Index, error) {
	base := strings.TrimRight(strings.TrimSpace(repoURL), "/")
	if base == "" {
		return nil, fmt.Errorf("helm repository URL is required")
	}
	parsedBase, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("parse helm repository URL %q: %w", repoURL, err)
	}
	scheme := strings.ToLower(parsedBase.Scheme)
	if (scheme != "http" && scheme != "https") || parsedBase.Host == "" {
		return nil, fmt.Errorf("unsupported helm repository URL %q", repoURL)
	}
	indexURL := base + "/index.yaml"

	var raw []byte
	if c.cache != nil {
		if cached, ok := c.cache.Get("index:" + indexURL); ok {
			raw = cached
		}
	}

	if raw == nil {
		var err error
		raw, err = c.getBytes(ctx, indexURL, maxIndexBytes)
		if err != nil {
			return nil, fmt.Errorf("fetch Helm index %s: %w", indexURL, err)
		}
		if c.cache != nil {
			c.cache.Set("index:"+indexURL, raw)
		}
	}

	var idx Index
	if err := yaml.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("parse Helm index %s: %w", indexURL, err)
	}
	return &idx, nil
}

// ListCharts lists all charts in the Helm repository index sorted alphabetically by chart name.
func (c *Client) ListCharts(ctx context.Context, repoURL string) ([]ChartSummary, error) {
	idx, err := c.FetchIndex(ctx, repoURL)
	if err != nil {
		return nil, err
	}
	out := make([]ChartSummary, 0, len(idx.Entries))
	for name, entries := range idx.Entries {
		if len(entries) == 0 {
			continue
		}
		best := pickLatestEntry(entries)
		out = append(out, ChartSummary{
			Name:        name,
			Version:     best.Version,
			AppVersion:  best.AppVersion,
			Description: best.Description,
			Deprecated:  best.Deprecated,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// FetchChartArchive downloads and digest-verifies the raw .tgz chart archive bytes
// for chartName/version (or latest if version is empty).
func (c *Client) FetchChartArchive(ctx context.Context, repoURL, chartName, version string) (tgzBytes []byte, resolvedVersion string, err error) {
	tgzBytes, _, selected, _, err := c.fetchChartArchiveWithMeta(ctx, repoURL, chartName, version)
	if err != nil {
		return nil, "", err
	}
	return tgzBytes, selected.Version, nil
}

// LoadChart downloads the chart tarball for chartName/version (or latest if version is empty)
// and extracts Chart.yaml, values.yaml, values.schema.json, and README.md.
func (c *Client) LoadChart(ctx context.Context, repoURL, chartName, version string) (*sources.ChartMetadata, error) {
	tgzBytes, chartURL, selected, entries, err := c.fetchChartArchiveWithMeta(ctx, repoURL, chartName, version)
	if err != nil {
		return nil, err
	}

	archive, err := sources.ExtractChartArchive(bytes.NewReader(tgzBytes))
	if err != nil {
		return nil, err
	}

	avail := buildVersionList(entries)
	ver := selected.Version
	if ver == "" {
		ver = archive.ChartYAML.Version
	}
	appVer := selected.AppVersion
	if appVer == "" {
		appVer = archive.ChartYAML.AppVersion
	}
	desc := archive.ChartYAML.Description
	if desc == "" {
		desc = selected.Description
	}
	home := archive.ChartYAML.Home
	if home == "" {
		home = selected.Home
	}

	return &sources.ChartMetadata{
		Name:              archive.ChartYAML.Name,
		NormalizedName:    ir.ToDNS1123(archive.ChartYAML.Name),
		Version:           ver,
		AppVersion:        appVer,
		Description:       desc,
		HomeURL:           home,
		ContentURL:        chartURL,
		Keywords:          archive.ChartYAML.Keywords,
		Deprecated:        selected.Deprecated || archive.ChartYAML.Deprecated,
		Source: ir.ChartSource{
			Kind:    ir.SourceHelmRepo,
			RepoURL: strings.TrimRight(strings.TrimSpace(repoURL), "/"),
			Chart:   archive.ChartYAML.Name,
			Version: ver,
		},
		AvailableVersions: avail,
		DefaultValuesYAML: archive.ValuesYAML,
		ValuesSchemaJSON:  archive.ValuesSchemaJSON,
		HasValuesSchema:   archive.ValuesSchemaJSON != "",
		Readme:            archive.Readme,
	}, nil
}

func (c *Client) fetchChartArchiveWithMeta(ctx context.Context, repoURL, chartName, version string) ([]byte, string, IndexEntry, []IndexEntry, error) {
	idx, err := c.FetchIndex(ctx, repoURL)
	if err != nil {
		return nil, "", IndexEntry{}, nil, err
	}
	entries := idx.Entries[chartName]
	if len(entries) == 0 {
		return nil, "", IndexEntry{}, nil, fmt.Errorf("chart %q not found in repository %s", chartName, repoURL)
	}

	var selected *IndexEntry
	if strings.TrimSpace(version) == "" {
		best := pickLatestEntry(entries)
		selected = &best
	} else {
		for i := range entries {
			if entries[i].Version == version {
				selected = &entries[i]
				break
			}
		}
		if selected == nil {
			return nil, "", IndexEntry{}, nil, fmt.Errorf("version %q of chart %q not found in repository %s", version, chartName, repoURL)
		}
	}

	if len(selected.URLs) == 0 {
		return nil, "", IndexEntry{}, nil, fmt.Errorf("chart %s@%s has no download URLs in index.yaml", chartName, selected.Version)
	}

	hasDigest := strings.TrimSpace(selected.Digest) != ""
	chartURL, err := resolveArchiveURL(repoURL, selected.URLs[0], hasDigest)
	if err != nil {
		return nil, "", IndexEntry{}, nil, err
	}

	var tgzBytes []byte
	fromCache := false
	if c.cache != nil {
		if cached, ok := c.cache.Get("tgz:" + chartURL); ok {
			tgzBytes = cached
			fromCache = true
		}
	}
	if tgzBytes == nil {
		tgzBytes, err = c.getBytes(ctx, chartURL, maxIndexBytes)
		if err != nil {
			return nil, "", IndexEntry{}, nil, fmt.Errorf("download chart archive %s: %w", chartURL, err)
		}
	}
	if hasDigest {
		if err := verifyArchiveDigest(tgzBytes, selected.Digest); err != nil {
			return nil, "", IndexEntry{}, nil, fmt.Errorf("verify chart archive %s: %w", chartURL, err)
		}
	}
	if !fromCache && c.cache != nil {
		c.cache.Set("tgz:"+chartURL, tgzBytes)
	}
	return tgzBytes, chartURL, *selected, entries, nil
}

// resolveArchiveURL resolves an index.yaml chart URL against the repository URL and
// restricts it to http/https. An https repository may only point at an http archive
// when the index entry carries a digest: the digest arrives over TLS with the index,
// so it protects the archive regardless of the transport used to download it.
func resolveArchiveURL(repoURL, entryURL string, hasDigest bool) (string, error) {
	baseStr := strings.TrimRight(strings.TrimSpace(repoURL), "/") + "/"
	base, err := url.Parse(baseStr)
	if err != nil {
		return "", fmt.Errorf("parse repo URL %q: %w", repoURL, err)
	}
	baseScheme := strings.ToLower(base.Scheme)
	if (baseScheme != "http" && baseScheme != "https") || base.Host == "" {
		return "", fmt.Errorf("unsupported helm repository URL %q", repoURL)
	}

	parsedEntry, err := url.Parse(strings.TrimSpace(entryURL))
	if err != nil {
		return "", fmt.Errorf("parse chart URL %q: %w", entryURL, err)
	}
	resolved := base.ResolveReference(parsedEntry)
	resScheme := strings.ToLower(resolved.Scheme)
	if (resScheme != "http" && resScheme != "https") || resolved.Host == "" {
		return "", fmt.Errorf("unsupported chart archive URL %q", resolved.String())
	}
	if baseScheme == "https" && resScheme != "https" && !hasDigest {
		return "", fmt.Errorf("refusing HTTPS-to-%s downgrade for chart archive URL %q without an index digest", resolved.Scheme, resolved.String())
	}
	return resolved.String(), nil
}

func verifyArchiveDigest(data []byte, expected string) error {
	want := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(expected)), "sha256:")
	if len(want) != 64 {
		return fmt.Errorf("invalid sha256 digest %q", expected)
	}
	if _, err := hex.DecodeString(want); err != nil {
		return fmt.Errorf("invalid sha256 digest %q: %w", expected, err)
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if got != want {
		return fmt.Errorf("digest mismatch: got %s, want %s", got, want)
	}
	return nil
}

func pickLatestEntry(entries []IndexEntry) IndexEntry {
	byVer := make(map[string]IndexEntry, len(entries))
	nonDeprecated := make([]string, 0, len(entries))
	all := make([]string, 0, len(entries))
	for _, e := range entries {
		if _, exists := byVer[e.Version]; !exists {
			byVer[e.Version] = e
			all = append(all, e.Version)
			if !e.Deprecated {
				nonDeprecated = append(nonDeprecated, e.Version)
			}
		}
	}
	pool := nonDeprecated
	if len(pool) == 0 {
		pool = all
	}
	sources.SortVersionsDesc(pool)
	return byVer[pool[0]]
}

func buildVersionList(entries []IndexEntry) []sources.VersionInfo {
	byVer := make(map[string]IndexEntry, len(entries))
	vers := make([]string, 0, len(entries))
	for _, e := range entries {
		if _, exists := byVer[e.Version]; !exists {
			byVer[e.Version] = e
			vers = append(vers, e.Version)
		}
	}
	sources.SortVersionsDesc(vers)
	out := make([]sources.VersionInfo, 0, len(vers))
	for _, v := range vers {
		e := byVer[v]
		out = append(out, sources.VersionInfo{
			Version:    e.Version,
			AppVersion: e.AppVersion,
			CreatedAt:  e.Created,
		})
	}
	return out
}

func (c *Client) getBytes(ctx context.Context, targetURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, targetURL)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("response from %s exceeds %d bytes limit", targetURL, limit)
	}
	return body, nil
}
