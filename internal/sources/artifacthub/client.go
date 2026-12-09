package artifacthub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/internal/sources/cache"
)

const (
	defaultBaseURL   = "https://artifacthub.io"
	defaultUserAgent = "sextant/0.2"
	defaultCacheTTL  = 5 * time.Minute
	maxBodyBytes     = 10 << 20
)

// Client queries the public Artifact Hub v1 REST API for Helm charts, values, and schemas.
type Client struct {
	baseURL    string
	httpClient *http.Client
	cache      *cache.Cache
	userAgent  string
}

// Option customizes an Artifact Hub Client.
type Option func(*Client)

// WithBaseURL overrides the Artifact Hub API base URL (primarily for testing).
func WithBaseURL(baseURL string) Option {
	return func(c *Client) {
		if baseURL != "" {
			c.baseURL = strings.TrimRight(baseURL, "/")
		}
	}
}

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

// NewClient constructs an Artifact Hub v1 client with sensible defaults and local disk caching.
func NewClient(opts ...Option) *Client {
	c := &Client{
		baseURL: defaultBaseURL,
		httpClient: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: sources.NoDowngradeCheckRedirect,
		},
		cache:     cache.New(defaultCacheTTL, cache.DefaultDiskDir("artifacthub")),
		userAgent: defaultUserAgent,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// SearchOptions filters and paginates Artifact Hub Helm chart searches.
type SearchOptions struct {
	Query             string
	Sort              string // relevance, stars, last_updated
	Official          bool
	VerifiedPublisher bool
	CNCF              bool
	IncludeDeprecated bool
	Limit             int
	Offset            int
}

// PackageSummary represents one Helm chart result returned by Artifact Hub search.
type PackageSummary struct {
	PackageID         string `json:"packageId"`
	Name              string `json:"name"`
	NormalizedName    string `json:"normalizedName"`
	Version           string `json:"version"`
	AppVersion        string `json:"appVersion,omitempty"`
	Description       string `json:"description,omitempty"`
	Stars             int    `json:"stars"`
	Official          bool   `json:"official,omitempty"`
	VerifiedPublisher bool   `json:"verifiedPublisher,omitempty"`
	CNCF              bool   `json:"cncf,omitempty"`
	Deprecated        bool   `json:"deprecated,omitempty"`
	HasValuesSchema   bool   `json:"hasValuesSchema,omitempty"`
	RepoName          string `json:"repoName"`
	RepoDisplayName   string `json:"repoDisplayName,omitempty"`
	RepoURL           string `json:"repoUrl"`
	OrgName           string `json:"orgName,omitempty"`
	IsOCI             bool   `json:"isOci,omitempty"`
}

// SearchResult bundles search hits with total matching package count.
type SearchResult struct {
	Packages []PackageSummary `json:"packages"`
	Total    int              `json:"total"`
}

type apiRepository struct {
	Name              string `json:"name"`
	DisplayName       string `json:"display_name"`
	URL               string `json:"url"`
	Official          bool   `json:"official"`
	VerifiedPublisher bool   `json:"verified_publisher"`
	CNCF              bool   `json:"cncf"`
	OrganizationName  string `json:"organization_name"`
}

type apiSearchResponse struct {
	Packages []struct {
		PackageID       string        `json:"package_id"`
		Name            string        `json:"name"`
		NormalizedName  string        `json:"normalized_name"`
		Version         string        `json:"version"`
		AppVersion      string        `json:"app_version"`
		Description     string        `json:"description"`
		Stars           int           `json:"stars"`
		Official        bool          `json:"official"`
		CNCF            bool          `json:"cncf"`
		Deprecated      bool          `json:"deprecated"`
		HasValuesSchema bool          `json:"has_values_schema"`
		Repository      apiRepository `json:"repository"`
	} `json:"packages"`
}

type cachedSearchEnvelope struct {
	Total int             `json:"total"`
	Body  json.RawMessage `json:"body"`
}

// Search queries Artifact Hub for Helm charts (kind=0).
func (c *Client) Search(ctx context.Context, opts SearchOptions) (*SearchResult, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 60 {
		limit = 60
	}

	q := url.Values{}
	q.Set("kind", "0")
	q.Set("facets", "false")
	q.Set("limit", strconv.Itoa(limit))
	if opts.Offset > 0 {
		q.Set("offset", strconv.Itoa(opts.Offset))
	}
	if trimmed := strings.TrimSpace(opts.Query); trimmed != "" {
		q.Set("ts_query_web", trimmed)
	}
	if opts.Sort != "" {
		q.Set("sort", opts.Sort)
	}
	if opts.Official {
		q.Set("official", "true")
	}
	if opts.VerifiedPublisher {
		q.Set("verified_publisher", "true")
	}
	if opts.CNCF {
		q.Set("cncf", "true")
	}
	if opts.IncludeDeprecated {
		q.Set("deprecated", "true")
	}

	endpoint := c.baseURL + "/api/v1/packages/search?" + q.Encode()
	var body []byte
	total := 0

	if c.cache != nil {
		if raw, ok := c.cache.Get("search:" + endpoint); ok {
			var env cachedSearchEnvelope
			if err := json.Unmarshal(raw, &env); err == nil {
				body = env.Body
				total = env.Total
			}
		}
	}

	if body == nil {
		var hdr http.Header
		var status int
		var err error
		body, hdr, status, err = c.doGet(ctx, endpoint)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("artifact hub search failed with HTTP %d", status)
		}
		if tc := hdr.Get("Pagination-Total-Count"); tc != "" {
			if n, convErr := strconv.Atoi(tc); convErr == nil {
				total = n
			}
		}
		if c.cache != nil {
			if raw, err := json.Marshal(cachedSearchEnvelope{Total: total, Body: body}); err == nil {
				c.cache.Set("search:"+endpoint, raw)
			}
		}
	}

	var apiResp apiSearchResponse
	if err := json.Unmarshal(body, &apiResp); err != nil {
		return nil, fmt.Errorf("decode artifact hub search response: %w", err)
	}
	if total == 0 {
		total = len(apiResp.Packages)
	}

	out := &SearchResult{
		Packages: make([]PackageSummary, 0, len(apiResp.Packages)),
		Total:    total,
	}
	for _, p := range apiResp.Packages {
		normName := p.NormalizedName
		if normName == "" {
			normName = p.Name
		}
		out.Packages = append(out.Packages, PackageSummary{
			PackageID:         p.PackageID,
			Name:              p.Name,
			NormalizedName:    normName,
			Version:           p.Version,
			AppVersion:        p.AppVersion,
			Description:       p.Description,
			Stars:             p.Stars,
			Official:          p.Official || p.Repository.Official,
			VerifiedPublisher: p.Repository.VerifiedPublisher,
			CNCF:              p.CNCF || p.Repository.CNCF,
			Deprecated:        p.Deprecated,
			HasValuesSchema:   p.HasValuesSchema,
			RepoName:          p.Repository.Name,
			RepoDisplayName:   p.Repository.DisplayName,
			RepoURL:           p.Repository.URL,
			OrgName:           p.Repository.OrganizationName,
			IsOCI:             strings.HasPrefix(p.Repository.URL, "oci://"),
		})
	}
	return out, nil
}

type apiPackageDetails struct {
	PackageID       string   `json:"package_id"`
	Name            string   `json:"name"`
	NormalizedName  string   `json:"normalized_name"`
	Version         string   `json:"version"`
	AppVersion      string   `json:"app_version"`
	Description     string   `json:"description"`
	HomeURL         string   `json:"home_url"`
	ContentURL      string   `json:"content_url"`
	Keywords        []string `json:"keywords"`
	Deprecated      bool     `json:"deprecated"`
	HasValuesSchema bool     `json:"has_values_schema"`
	Readme          string   `json:"readme"`
	AvailableVersions []struct {
		Version    string `json:"version"`
		AppVersion string `json:"app_version"`
		Prerelease bool   `json:"prerelease"`
		TS         int64  `json:"ts"`
	} `json:"available_versions"`
	SecurityReportSummary *sources.SecuritySummary `json:"security_report_summary"`
	Repository            apiRepository            `json:"repository"`
}

// GetPackage fetches detailed package metadata for repoName/pkgName (and optional version).
func (c *Client) GetPackage(ctx context.Context, repoName, pkgName, version string) (*sources.ChartMetadata, error) {
	if strings.TrimSpace(repoName) == "" || strings.TrimSpace(pkgName) == "" {
		return nil, fmt.Errorf("repository and package names are required")
	}

	endpoint := fmt.Sprintf("%s/api/v1/packages/helm/%s/%s",
		c.baseURL, url.PathEscape(repoName), url.PathEscape(pkgName))
	if strings.TrimSpace(version) != "" {
		endpoint += "/" + url.PathEscape(strings.TrimSpace(version))
	}

	body, err := c.cachedGet(ctx, "pkg:"+endpoint, endpoint)
	if err != nil {
		return nil, err
	}

	var raw apiPackageDetails
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode package details: %w", err)
	}

	source, err := deriveChartSource(raw)
	if err != nil {
		return nil, err
	}

	versions := make([]sources.VersionInfo, 0, len(raw.AvailableVersions))
	for _, av := range raw.AvailableVersions {
		vi := sources.VersionInfo{
			Version:    av.Version,
			AppVersion: av.AppVersion,
			Prerelease: av.Prerelease,
		}
		if av.TS > 0 {
			vi.CreatedAt = time.Unix(av.TS, 0).UTC()
		}
		versions = append(versions, vi)
	}

	normName := raw.NormalizedName
	if normName == "" {
		normName = raw.Name
	}

	return &sources.ChartMetadata{
		PackageID:         raw.PackageID,
		Name:              raw.Name,
		NormalizedName:    normName,
		Version:           raw.Version,
		AppVersion:        raw.AppVersion,
		Description:       raw.Description,
		HomeURL:           raw.HomeURL,
		ContentURL:        raw.ContentURL,
		Keywords:          raw.Keywords,
		Deprecated:        raw.Deprecated,
		Source:            source,
		AvailableVersions: versions,
		HasValuesSchema:   raw.HasValuesSchema,
		Readme:            raw.Readme,
		SecuritySummary:   raw.SecurityReportSummary,
		Repository: &sources.RepositoryInfo{
			Name:              raw.Repository.Name,
			DisplayName:       raw.Repository.DisplayName,
			URL:               raw.Repository.URL,
			OrgName:           raw.Repository.OrganizationName,
			Official:          raw.Repository.Official,
			VerifiedPublisher: raw.Repository.VerifiedPublisher,
			CNCF:              raw.Repository.CNCF,
		},
	}, nil
}

// GetDefaultValues fetches the raw default values.yaml for a package version.
// Returns "", nil when unavailable (404 or SPA HTML fallback).
func (c *Client) GetDefaultValues(ctx context.Context, packageID, version string) (string, error) {
	if packageID == "" || version == "" {
		return "", nil
	}
	endpoint := fmt.Sprintf("%s/api/v1/packages/%s/%s/values",
		c.baseURL, url.PathEscape(packageID), url.PathEscape(version))
	return c.fetchOptionalText(ctx, "values:"+endpoint, endpoint)
}

// GetValuesSchema fetches the raw values.schema.json for a package version.
// Returns "", nil when unavailable (404, empty, or SPA HTML fallback).
func (c *Client) GetValuesSchema(ctx context.Context, packageID, version string) (string, error) {
	if packageID == "" || version == "" {
		return "", nil
	}
	endpoint := fmt.Sprintf("%s/api/v1/packages/%s/%s/values-schema",
		c.baseURL, url.PathEscape(packageID), url.PathEscape(version))
	return c.fetchOptionalText(ctx, "schema:"+endpoint, endpoint)
}

// LoadFullChart fetches package metadata alongside default values and JSON values schema concurrently.
func (c *Client) LoadFullChart(ctx context.Context, repoName, pkgName, version string) (*sources.ChartMetadata, error) {
	meta, err := c.GetPackage(ctx, repoName, pkgName, version)
	if err != nil {
		return nil, err
	}

	var (
		wg          sync.WaitGroup
		valuesYAML  string
		schemaJSON  string
		schemaErr   error
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		if v, err := c.GetDefaultValues(ctx, meta.PackageID, meta.Version); err == nil {
			valuesYAML = v
		}
	}()

	if meta.HasValuesSchema {
		wg.Add(1)
		go func() {
			defer wg.Done()
			schemaJSON, schemaErr = c.GetValuesSchema(ctx, meta.PackageID, meta.Version)
		}()
	}

	wg.Wait()
	if schemaErr != nil {
		return nil, schemaErr
	}

	meta.DefaultValuesYAML = valuesYAML
	meta.ValuesSchemaJSON = schemaJSON
	return meta, nil
}

func deriveChartSource(raw apiPackageDetails) (ir.ChartSource, error) {
	ociCandidate := ""
	switch {
	case strings.HasPrefix(raw.Repository.URL, "oci://"):
		ociCandidate = strings.TrimRight(raw.Repository.URL, "/")
		if !strings.HasSuffix(ociCandidate, "/"+raw.Name) {
			ociCandidate += "/" + raw.Name
		}
	case strings.HasPrefix(raw.ContentURL, "oci://"):
		ociCandidate = stripOCITagOrDigest(raw.ContentURL)
	}

	if ociCandidate != "" {
		reg, repoPath, chart, err := ir.ParseOCIReference(ociCandidate)
		if err != nil {
			return ir.ChartSource{}, fmt.Errorf("parse Artifact Hub OCI URL %q: %w", ociCandidate, err)
		}
		return ir.ChartSource{
			Kind:           ir.SourceOCI,
			Registry:       reg,
			RepositoryPath: repoPath,
			Chart:          chart,
			Version:        raw.Version,
		}, nil
	}

	return ir.ChartSource{
		Kind:    ir.SourceHelmRepo,
		RepoURL: raw.Repository.URL,
		Chart:   raw.Name,
		Version: raw.Version,
	}, nil
}

// stripOCITagOrDigest trims a trailing :tag or @digest on the final OCI path segment while preserving registry ports.
func stripOCITagOrDigest(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if idx := strings.IndexByte(trimmed, '@'); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	lastSlash := strings.LastIndexByte(trimmed, '/')
	if lastSlash >= 0 {
		if colon := strings.IndexByte(trimmed[lastSlash+1:], ':'); colon >= 0 {
			trimmed = trimmed[:lastSlash+1+colon]
		}
	}
	return trimmed
}

func (c *Client) cachedGet(ctx context.Context, cacheKey, endpoint string) ([]byte, error) {
	if c.cache != nil {
		if data, ok := c.cache.Get(cacheKey); ok {
			return data, nil
		}
	}
	body, _, status, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("artifact hub request %s failed with HTTP %d", endpoint, status)
	}
	if c.cache != nil {
		c.cache.Set(cacheKey, body)
	}
	return body, nil
}

func (c *Client) fetchOptionalText(ctx context.Context, cacheKey, endpoint string) (string, error) {
	if c.cache != nil {
		if data, ok := c.cache.Get(cacheKey); ok {
			return string(data), nil
		}
	}
	body, hdr, status, err := c.doGet(ctx, endpoint)
	if err != nil {
		return "", err
	}
	if status == http.StatusNotFound || len(body) == 0 {
		return "", nil
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("artifact hub request %s failed with HTTP %d", endpoint, status)
	}
	ct := strings.ToLower(hdr.Get("Content-Type"))
	if strings.Contains(ct, "text/html") {
		return "", nil
	}
	if c.cache != nil {
		c.cache.Set(cacheKey, body)
	}
	return string(body), nil
}

func (c *Client) doGet(ctx context.Context, endpoint string) ([]byte, http.Header, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nil, 0, err
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json, application/yaml, text/plain;q=0.9")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, nil, 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, resp.Header, resp.StatusCode, err
	}
	return body, resp.Header, resp.StatusCode, nil
}
