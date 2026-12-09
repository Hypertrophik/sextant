package helmtemplate_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sextant/internal/helmtemplate"
	"sextant/internal/ir"
)

func createSampleChartDir(t *testing.T, root string) string {
	t.Helper()
	chartDir := filepath.Join(root, "demo")
	for _, dir := range []string{
		chartDir,
		filepath.Join(chartDir, "templates"),
		filepath.Join(chartDir, "crds"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	files := map[string]string{
		"Chart.yaml":  "apiVersion: v2\nname: demo\nversion: 1.0.0\nappVersion: 2.0.0\n",
		"values.yaml": "replicaCount: 1\nservice:\n  port: 8080\n",
		"templates/_helpers.tpl": `{{- define "demo.fullname" -}}
{{ .Release.Name }}
{{- end -}}
`,
		"templates/deployment.yaml": `apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ include "demo.fullname" . }}
  namespace: {{ .Release.Namespace }}
spec:
  replicas: {{ .Values.replicaCount }}
  template:
    spec:
      containers:
        - name: demo
          image: nginx:{{ .Capabilities.KubeVersion.Major }}.{{ .Capabilities.KubeVersion.Minor }}
`,
		"templates/service.yaml": `apiVersion: v1
kind: Service
metadata:
  name: {{ include "demo.fullname" . }}
spec:
  ports:
    - port: {{ .Values.service.port }}
`,
		"templates/empty.yaml": `# only comment when disabled
{{- if false }}
kind: ConfigMap
{{- end }}
`,
		"templates/NOTES.txt": `Service {{ include "demo.fullname" . }} deployed in {{ .Release.Namespace }}.`,
		"crds/demo-crd.yaml": `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
`,
	}

	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(chartDir, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return chartDir
}

func archiveDirToTgz(t *testing.T, chartDir, outPath string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	baseDir := filepath.Dir(chartDir)
	err := filepath.Walk(chartDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(baseDir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{
			Name: filepath.ToSlash(rel),
			Mode: 0o644,
			Size: int64(len(data)),
		}); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHelmTemplateRenderDirAndTgz(t *testing.T) {
	tmp := t.TempDir()
	chartDir := createSampleChartDir(t, tmp)
	tgzPath := filepath.Join(tmp, "demo-1.0.0.tgz")
	archiveDirToTgz(t, chartDir, tgzPath)

	renderer := helmtemplate.NewRenderer(nil, nil)

	for _, tc := range []struct {
		name        string
		localPath   string
		includeCRDs bool
	}{
		{name: "dir-no-crds", localPath: chartDir, includeCRDs: false},
		{name: "tgz-with-crds", localPath: tgzPath, includeCRDs: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := renderer.Render(context.Background(), helmtemplate.Request{
				ReleaseName: "my-demo",
				Namespace:   "apps",
				Source: ir.ChartSource{
					Kind:      ir.SourceLocal,
					LocalPath: tc.localPath,
				},
				Values:      map[string]any{"replicaCount": 3},
				IncludeCRDs: tc.includeCRDs,
				KubeVersion: "1.31.0",
			})
			if err != nil {
				t.Fatalf("Render() error: %v", err)
			}
			if !strings.Contains(res.Notes, "Service my-demo deployed in apps.") {
				t.Fatalf("expected NOTES.txt extracted, got %q", res.Notes)
			}

			combined := helmtemplate.FormatCombinedYAML(res)
			if !strings.Contains(combined, "replicas: 3") || !strings.Contains(combined, "image: nginx:1.31") {
				t.Fatalf("expected overrides and kubeVersion in rendered templates:\n%s", combined)
			}
			if strings.Contains(combined, "_helpers.tpl") || strings.Contains(combined, "empty.yaml") || strings.Contains(combined, "NOTES.txt") {
				t.Fatalf("partials, empty files, or NOTES.txt should not appear in manifest files:\n%s", combined)
			}
			hasCRD := strings.Contains(combined, "widgets.example.com")
			if tc.includeCRDs != hasCRD {
				t.Fatalf("includeCRDs=%v mismatch with combined YAML:\n%s", tc.includeCRDs, combined)
			}
		})
	}
}

func TestHelmTemplateRejectsArchiveLimitsAndTraversal(t *testing.T) {
	tmp := t.TempDir()
	badTgz := filepath.Join(tmp, "traversal.tgz")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	payload := []byte("evil")
	if err := tw.WriteHeader(&tar.Header{
		Name: "../etc/passwd",
		Mode: 0o644,
		Size: int64(len(payload)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()
	if err := os.WriteFile(badTgz, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	renderer := helmtemplate.NewRenderer(nil, nil)
	if _, err := renderer.Render(context.Background(), helmtemplate.Request{
		Source: ir.ChartSource{
			Kind:      ir.SourceLocal,
			LocalPath: badTgz,
		},
	}); err == nil {
		t.Fatalf("expected unsafe path traversal archive to fail")
	}

	// Verify >100 MiB decompression bomb is rejected safely before loading.
	bombTgz := filepath.Join(tmp, "bomb.tgz")
	buf.Reset()
	gz = gzip.NewWriter(&buf)
	tw = tar.NewWriter(gz)
	const fileSize = 10 << 20
	zeroBlock := make([]byte, fileSize)
	for i := range 11 { // 110 MiB total decompressed > 100 MiB limit (each file <= 10 MiB)
		name := "demo/big-" + string(rune('a'+i)) + ".txt"
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o644,
			Size: fileSize,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(zeroBlock); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	if err := os.WriteFile(bombTgz, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := renderer.Render(context.Background(), helmtemplate.Request{
		Source: ir.ChartSource{
			Kind:      ir.SourceLocal,
			LocalPath: bombTgz,
		},
	}); err == nil {
		t.Fatalf("expected decompression bomb archive to fail")
	}
}

func TestHelmTemplateRejectsSymlinkEscapingChartDir(t *testing.T) {
	tmp := t.TempDir()
	chartDir := createSampleChartDir(t, tmp)
	secret := filepath.Join(tmp, "secret.txt")
	if err := os.WriteFile(secret, []byte("top-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(chartDir, "leak.txt")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	r := helmtemplate.NewRenderer(nil, nil)
	_, err := r.Render(context.Background(), helmtemplate.Request{
		Source: ir.ChartSource{Kind: ir.SourceLocal, LocalPath: chartDir},
	})
	if err == nil || !strings.Contains(err.Error(), "points outside the chart directory") {
		t.Fatalf("expected escaping symlink to be rejected, got: %v", err)
	}

	// A link that stays inside the chart directory is still allowed.
	if err := os.Remove(filepath.Join(chartDir, "leak.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("values.yaml", filepath.Join(chartDir, "values-link.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Render(context.Background(), helmtemplate.Request{
		Source: ir.ChartSource{Kind: ir.SourceLocal, LocalPath: chartDir},
	}); err != nil {
		t.Fatalf("expected in-chart symlink to be allowed, got: %v", err)
	}
}
