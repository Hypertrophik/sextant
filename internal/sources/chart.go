package sources

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"sextant/internal/ir"
)

const (
	maxArchiveBytes      = 50 << 20  // 50 MiB compressed chart archive cap
	maxDecompressedBytes = 100 << 20 // 100 MiB total decompressed tar stream cap
	maxTarEntries        = 10000     // maximum tar entries processed per archive
	maxFileBytes         = 10 << 20  // 10 MiB individual chart metadata file cap
)

// VersionInfo describes one available release version of a Helm chart.
type VersionInfo struct {
	Version    string    `json:"version" yaml:"version"`
	AppVersion string    `json:"appVersion,omitempty" yaml:"appVersion,omitempty"`
	Prerelease bool      `json:"prerelease,omitempty" yaml:"prerelease,omitempty"`
	CreatedAt  time.Time `json:"createdAt,omitempty" yaml:"createdAt,omitempty"`
}

// SecuritySummary holds container vulnerability counts reported by Artifact Hub.
type SecuritySummary struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
	Unknown  int `json:"unknown"`
}

// RepositoryInfo describes the source repository hosting a Helm chart.
type RepositoryInfo struct {
	Name              string `json:"name"`
	DisplayName       string `json:"displayName,omitempty"`
	URL               string `json:"url"`
	OrgName           string `json:"orgName,omitempty"`
	Official          bool   `json:"official,omitempty"`
	VerifiedPublisher bool   `json:"verifiedPublisher,omitempty"`
	CNCF              bool   `json:"cncf,omitempty"`
}

// ChartMetadata captures normalized Helm chart metadata, source coordinates, defaults, and schema.
type ChartMetadata struct {
	PackageID         string           `json:"packageId,omitempty"`
	Name              string           `json:"name"`
	NormalizedName    string           `json:"normalizedName,omitempty"`
	Version           string           `json:"version"`
	AppVersion        string           `json:"appVersion,omitempty"`
	Description       string           `json:"description,omitempty"`
	HomeURL           string           `json:"homeUrl,omitempty"`
	ContentURL        string           `json:"contentUrl,omitempty"`
	Keywords          []string         `json:"keywords,omitempty"`
	Deprecated        bool             `json:"deprecated,omitempty"`
	Source            ir.ChartSource   `json:"source"`
	AvailableVersions []VersionInfo    `json:"availableVersions,omitempty"`
	DefaultValuesYAML string           `json:"defaultValuesYaml,omitempty"`
	ValuesSchemaJSON  string           `json:"valuesSchemaJson,omitempty"`
	HasValuesSchema   bool             `json:"hasValuesSchema,omitempty"`
	Readme            string           `json:"readme,omitempty"`
	SecuritySummary   *SecuritySummary `json:"securitySummary,omitempty"`
	Repository        *RepositoryInfo  `json:"repository,omitempty"`
}

// ChartYAML represents relevant fields parsed from a Helm chart's Chart.yaml file.
type ChartYAML struct {
	APIVersion  string   `yaml:"apiVersion"`
	Name        string   `yaml:"name"`
	Version     string   `yaml:"version"`
	AppVersion  string   `yaml:"appVersion"`
	Description string   `yaml:"description"`
	Home        string   `yaml:"home"`
	Keywords    []string `yaml:"keywords"`
	Deprecated  bool     `yaml:"deprecated"`
}

// ArchiveContents holds root-level metadata files extracted from a Helm chart .tgz archive.
type ArchiveContents struct {
	ChartYAML        ChartYAML
	ValuesYAML       string
	ValuesSchemaJSON string
	Readme           string
}

// ExtractChartArchive reads a .tar.gz Helm chart archive and extracts root-level
// Chart.yaml, values.yaml, values.schema.json, and README.md while ignoring vendored subcharts.
func ExtractChartArchive(r io.Reader) (*ArchiveContents, error) {
	out, err := extractChartArchive(r)
	if errors.Is(err, errDecompressedTooLarge) {
		return nil, fmt.Errorf("decompressed chart archive exceeds %d bytes limit", maxDecompressedBytes)
	}
	return out, err
}

// CheckArchiveLimits validates a .tar.gz chart archive stream against compressed size,
// decompressed size, tar entry count, per-entry size, path traversal, and link rules
// before handing bytes off to third-party archive loaders.
func CheckArchiveLimits(r io.Reader) error {
	gz, err := gzip.NewReader(&capReader{r: r, remaining: maxArchiveBytes})
	if err != nil {
		if errors.Is(err, errDecompressedTooLarge) {
			return fmt.Errorf("compressed chart archive exceeds %d bytes limit", maxArchiveBytes)
		}
		return fmt.Errorf("open gzip chart archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(&capReader{r: gz, remaining: maxDecompressedBytes})
	entries := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			if errors.Is(err, errDecompressedTooLarge) {
				return fmt.Errorf("decompressed chart archive exceeds %d bytes limit", maxDecompressedBytes)
			}
			return fmt.Errorf("read tar archive: %w", err)
		}
		entries++
		if entries > maxTarEntries {
			return fmt.Errorf("chart archive exceeds %d tar entries limit", maxTarEntries)
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return fmt.Errorf("chart archive contains disallowed link entry %q", hdr.Name)
		}
		cleaned := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if strings.HasPrefix(cleaned, "..") || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(hdr.Name, "/") {
			return fmt.Errorf("chart archive contains unsafe path %q", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if hdr.Size > maxFileBytes {
			return fmt.Errorf("chart archive entry %q exceeds %d bytes limit", hdr.Name, maxFileBytes)
		}
		if _, err := readLimited(tr); err != nil {
			if errors.Is(err, errDecompressedTooLarge) {
				return fmt.Errorf("decompressed chart archive exceeds %d bytes limit", maxDecompressedBytes)
			}
			return fmt.Errorf("read entry %q: %w", hdr.Name, err)
		}
	}
}

func extractChartArchive(r io.Reader) (*ArchiveContents, error) {
	gz, err := gzip.NewReader(io.LimitReader(r, maxArchiveBytes))
	if err != nil {
		return nil, fmt.Errorf("open gzip chart archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(&capReader{r: gz, remaining: maxDecompressedBytes})
	out := &ArchiveContents{}
	foundChartYAML := false
	entries := 0

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar archive: %w", err)
		}
		entries++
		if entries > maxTarEntries {
			return nil, fmt.Errorf("chart archive exceeds %d tar entries limit", maxTarEntries)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}

		cleaned := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if cleaned == "." || strings.HasPrefix(cleaned, "..") || strings.HasPrefix(cleaned, "/") {
			continue
		}
		parts := strings.Split(cleaned, "/")
		// Only inspect root chart files (<chart>/<file> or flat <file>), skipping nested charts/<subchart>/...
		if len(parts) > 2 {
			continue
		}
		filename := parts[len(parts)-1]

		switch {
		case filename == "Chart.yaml":
			raw, err := readLimited(tr)
			if err != nil {
				return nil, fmt.Errorf("read Chart.yaml: %w", err)
			}
			if err := yaml.Unmarshal(raw, &out.ChartYAML); err != nil {
				return nil, fmt.Errorf("parse Chart.yaml: %w", err)
			}
			foundChartYAML = true
		case filename == "values.yaml":
			raw, err := readLimited(tr)
			if err != nil {
				return nil, fmt.Errorf("read values.yaml: %w", err)
			}
			out.ValuesYAML = string(raw)
		case filename == "values.schema.json":
			raw, err := readLimited(tr)
			if err != nil {
				return nil, fmt.Errorf("read values.schema.json: %w", err)
			}
			out.ValuesSchemaJSON = string(raw)
		case strings.EqualFold(filename, "readme.md") && out.Readme == "":
			raw, err := readLimited(tr)
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", filename, err)
			}
			out.Readme = string(raw)
		}
	}

	if !foundChartYAML || strings.TrimSpace(out.ChartYAML.Name) == "" {
		return nil, fmt.Errorf("invalid Helm chart archive: missing root Chart.yaml")
	}
	return out, nil
}

var errDecompressedTooLarge = errors.New("decompressed chart archive too large")

// capReader fails with errDecompressedTooLarge once more than remaining bytes are
// read, so every consumer (tar headers, skipped entries, file bodies) hits the cap
// through its normal error path instead of seeing a silent EOF.
type capReader struct {
	r         io.Reader
	remaining int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.remaining <= 0 {
		// Allow a probe for a clean EOF exactly at the limit.
		var one [1]byte
		n, err := c.r.Read(one[:])
		if n > 0 {
			return 0, errDecompressedTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.r.Read(p)
	c.remaining -= int64(n)
	return n, err
}

func readLimited(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxFileBytes {
		return nil, fmt.Errorf("file exceeds %d bytes limit", maxFileBytes)
	}
	return b, nil
}

type parsedVersion struct {
	raw        string
	isSemver   bool
	major      int
	minor      int
	patch      int
	prerelease string
}

// SortVersionsDesc sorts chart version strings newest-first (SemVer descending, then lexicographical).
func SortVersionsDesc(versions []string) {
	parsed := make([]parsedVersion, len(versions))
	for i, v := range versions {
		parsed[i] = parseVersion(v)
	}
	sort.SliceStable(parsed, func(i, j int) bool {
		a, b := parsed[i], parsed[j]
		if a.isSemver != b.isSemver {
			return a.isSemver
		}
		if a.isSemver {
			if a.major != b.major {
				return a.major > b.major
			}
			if a.minor != b.minor {
				return a.minor > b.minor
			}
			if a.patch != b.patch {
				return a.patch > b.patch
			}
			if (a.prerelease == "") != (b.prerelease == "") {
				return a.prerelease == ""
			}
			if a.prerelease != b.prerelease {
				return a.prerelease > b.prerelease
			}
		}
		return a.raw > b.raw
	})
	for i, p := range parsed {
		versions[i] = p.raw
	}
}

// PickLatestStableVersion selects the highest stable (non-prerelease) SemVer from versions,
// falling back to the highest sorted version when only prerelease or non-SemVer versions exist.
func PickLatestStableVersion(versions []string) string {
	if len(versions) == 0 {
		return ""
	}
	sorted := append([]string(nil), versions...)
	SortVersionsDesc(sorted)
	for _, v := range sorted {
		pv := parseVersion(v)
		if pv.isSemver && pv.prerelease == "" {
			return v
		}
	}
	return sorted[0]
}

func parseVersion(raw string) parsedVersion {
	pv := parsedVersion{raw: raw}
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pv.prerelease = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return pv
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return pv
	}
	pat := 0
	if len(parts) == 3 {
		var err3 error
		pat, err3 = strconv.Atoi(parts[2])
		if err3 != nil {
			return pv
		}
	}
	pv.isSemver = true
	pv.major = maj
	pv.minor = min
	pv.patch = pat
	return pv
}
