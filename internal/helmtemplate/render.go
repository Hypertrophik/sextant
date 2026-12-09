package helmtemplate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"helm.sh/helm/v4/pkg/chart/common"
	commonutil "helm.sh/helm/v4/pkg/chart/common/util"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	"helm.sh/helm/v4/pkg/engine"

	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/internal/sources/helmrepo"
	"sextant/internal/sources/oci"
)

const maxLocalArchiveBytes = 50 << 20

// Request configures an offline pure-Go `helm template` render operation.
type Request struct {
	ReleaseName string
	Namespace   string
	Source      ir.ChartSource
	Values      map[string]any
	IncludeCRDs bool
	KubeVersion string
}

// RenderedResource holds one rendered Kubernetes template or CRD file.
type RenderedResource struct {
	Path    string
	Content string
}

// Result holds sorted rendered manifests and optional chart NOTES.txt output.
type Result struct {
	Files []RenderedResource
	Notes string
}

// Renderer renders Helm chart templates offline using the Helm v3 Go SDK.
type Renderer struct {
	HelmRepo *helmrepo.Client
	OCI      *oci.Client
}

// NewRenderer constructs a Renderer using the supplied Helm repo and OCI clients.
func NewRenderer(hr *helmrepo.Client, oc *oci.Client) *Renderer {
	if hr == nil {
		hr = helmrepo.NewClient()
	}
	if oc == nil {
		oc = oci.NewClient(false)
	}
	return &Renderer{
		HelmRepo: hr,
		OCI:      oc,
	}
}

// Render loads the chart from disk or a remote Helm/OCI source and evaluates its templates.
func (r *Renderer) Render(ctx context.Context, req Request) (*Result, error) {
	ch, err := r.loadChart(ctx, req.Source)
	if err != nil {
		return nil, err
	}

	vals, err := normalizeValues(req.Values)
	if err != nil {
		return nil, err
	}

	if err := chartutil.ProcessDependencies(ch, common.Values(vals)); err != nil {
		return nil, fmt.Errorf("process chart dependencies: %w", err)
	}

	caps := common.DefaultCapabilities.Copy()
	if kvStr := strings.TrimSpace(req.KubeVersion); kvStr != "" {
		kv, err := common.ParseKubeVersion(kvStr)
		if err != nil {
			return nil, fmt.Errorf("invalid kubeVersion %q: %w", req.KubeVersion, err)
		}
		caps.KubeVersion = *kv
	}

	relName := strings.TrimSpace(req.ReleaseName)
	if relName == "" {
		if ch.Metadata != nil && ch.Metadata.Name != "" {
			relName = ir.ToDNS1123(ch.Metadata.Name)
		} else {
			relName = "release-name"
		}
	}
	ns := strings.TrimSpace(req.Namespace)
	if ns == "" {
		ns = "default"
	}

	renderVals, err := commonutil.ToRenderValues(ch, vals, common.ReleaseOptions{
		Name:      relName,
		Namespace: ns,
		Revision:  1,
		IsInstall: true,
	}, caps)
	if err != nil {
		return nil, fmt.Errorf("prepare Helm render values: %w", err)
	}

	// Keep EnableDNS disabled and omit cluster clients so templates render strictly offline.
	eng := engine.Engine{EnableDNS: false}
	rendered, err := eng.RenderWithContext(ctx, ch, renderVals)
	if err != nil {
		return nil, fmt.Errorf("render Helm templates: %w", err)
	}

	out := &Result{}
	if req.IncludeCRDs {
		for _, crd := range ch.CRDObjects() {
			if crd.File == nil || len(crd.File.Data) == 0 {
				continue
			}
			crdPath := strings.TrimPrefix(path.Clean(crd.Name), "/")
			out.Files = append(out.Files, RenderedResource{
				Path:    crdPath,
				Content: strings.TrimRight(string(crd.File.Data), "\r\n") + "\n",
			})
		}
		sort.Slice(out.Files, func(i, j int) bool {
			return out.Files[i].Path < out.Files[j].Path
		})
	}

	rootNotesPath := ""
	if ch.Name() != "" {
		rootNotesPath = ch.Name() + "/templates/NOTES.txt"
	}

	var tplPaths []string
	for name, content := range rendered {
		if name == rootNotesPath || (rootNotesPath == "" && strings.HasSuffix(name, "/templates/NOTES.txt")) {
			out.Notes = strings.TrimSpace(content)
			continue
		}
		base := path.Base(name)
		if base == "NOTES.txt" || strings.HasPrefix(base, "_") {
			continue
		}
		if isBlankOrCommentOnlyYAML(content) {
			continue
		}
		tplPaths = append(tplPaths, name)
	}
	sort.Strings(tplPaths)

	for _, name := range tplPaths {
		out.Files = append(out.Files, RenderedResource{
			Path:    name,
			Content: strings.TrimRight(rendered[name], "\r\n") + "\n",
		})
	}
	return out, nil
}

func (r *Renderer) loadChart(ctx context.Context, src ir.ChartSource) (*chart.Chart, error) {
	switch src.Kind {
	case ir.SourceLocal:
		if strings.TrimSpace(src.LocalPath) == "" {
			return nil, fmt.Errorf("local chart path is required for helm template rendering")
		}
		info, err := os.Stat(src.LocalPath)
		if err != nil {
			return nil, fmt.Errorf("stat local chart %q: %w", src.LocalPath, err)
		}
		if info.IsDir() {
			if err := rejectEscapingSymlinks(src.LocalPath); err != nil {
				return nil, err
			}
			return loader.LoadDir(src.LocalPath)
		}
		f, err := os.Open(src.LocalPath)
		if err != nil {
			return nil, fmt.Errorf("open local chart archive %q: %w", src.LocalPath, err)
		}
		defer f.Close()
		tgzBytes, err := io.ReadAll(io.LimitReader(f, maxLocalArchiveBytes+1))
		if err != nil {
			return nil, fmt.Errorf("read local chart archive %q: %w", src.LocalPath, err)
		}
		if len(tgzBytes) > maxLocalArchiveBytes {
			return nil, fmt.Errorf("chart archive %q exceeds %d bytes limit", src.LocalPath, maxLocalArchiveBytes)
		}
		return loadCheckedArchive(tgzBytes)

	case ir.SourceHelmRepo:
		if r.HelmRepo == nil {
			r.HelmRepo = helmrepo.NewClient()
		}
		tgzBytes, _, err := r.HelmRepo.FetchChartArchive(ctx, src.RepoURL, src.Chart, src.Version)
		if err != nil {
			return nil, err
		}
		return loadCheckedArchive(tgzBytes)

	case ir.SourceOCI:
		if r.OCI == nil {
			// Transport security is the caller's decision (via NewRenderer), never the
			// chart source's: a parsed manifest must not downgrade the fetch to plain HTTP.
			r.OCI = oci.NewClient(false)
		}
		tgzBytes, _, err := r.OCI.FetchChartArchive(ctx, src.FullOCIURL(), src.Version)
		if err != nil {
			return nil, err
		}
		return loadCheckedArchive(tgzBytes)

	case ir.SourceGit:
		return nil, fmt.Errorf("helm template preview does not automatically clone Git chart URLs (%q); clone locally and load via Local Chart", src.RepoURL)

	default:
		return nil, fmt.Errorf("unsupported chart source kind %q for helm template rendering", src.Kind)
	}
}

// rejectEscapingSymlinks fails if any symlink under dir resolves outside dir. Helm's
// directory loader follows symlinks, so a chart from an untrusted repository could
// otherwise pull arbitrary local files (keys, kubeconfigs, /proc/self/environ) into
// .Files and from there into rendered manifests.
func rejectEscapingSymlinks(dir string) error {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("resolve local chart %q: %w", dir, err)
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolve local chart %q: %w", dir, err)
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			return fmt.Errorf("local chart symlink %q: %w", p, err)
		}
		rel, err := filepath.Rel(root, target)
		if err != nil || !filepath.IsLocal(rel) {
			return fmt.Errorf("local chart symlink %q points outside the chart directory; package the chart with `helm package` or replace the link with a copy", p)
		}
		return nil
	})
}

func loadCheckedArchive(tgzBytes []byte) (*chart.Chart, error) {
	if err := sources.CheckArchiveLimits(bytes.NewReader(tgzBytes)); err != nil {
		return nil, err
	}
	return loader.LoadArchive(bytes.NewReader(tgzBytes))
}

func normalizeValues(in map[string]any) (map[string]any, error) {
	if len(in) == 0 {
		return map[string]any{}, nil
	}
	rawJSON, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("encode values for Helm rendering: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(rawJSON, &out); err != nil {
		return nil, fmt.Errorf("normalize values for Helm rendering: %w", err)
	}
	if out == nil {
		return map[string]any{}, nil
	}
	return out, nil
}

func isBlankOrCommentOnlyYAML(content string) bool {
	for line := range strings.SplitSeq(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "---" || trimmed == "..." || strings.HasPrefix(trimmed, "#") {
			continue
		}
		return false
	}
	return true
}

// FormatCombinedYAML formats rendered files with `# Source: <path>` separators,
// matching `helm template` output.
func FormatCombinedYAML(res *Result) string {
	if res == nil || len(res.Files) == 0 {
		return ""
	}
	var b strings.Builder
	for _, f := range res.Files {
		b.WriteString("---\n")
		b.WriteString("# Source: ")
		b.WriteString(f.Path)
		b.WriteByte('\n')
		b.WriteString(strings.TrimSpace(f.Content))
		b.WriteByte('\n')
	}
	return b.String()
}
