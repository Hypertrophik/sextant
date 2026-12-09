package helmrepo_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/internal/sources/helmrepo"
)

func buildChartArchiveBytes(t *testing.T, chartYAML, valuesYAML, schemaJSON string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		"demo/Chart.yaml":         chartYAML,
		"demo/values.yaml":        valuesYAML,
		"demo/values.schema.json": schemaJSON,
	}
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestHelmRepoListAndLoadChart(t *testing.T) {
	tgz := buildChartArchiveBytes(
		t,
		"apiVersion: v2\nname: demo\nversion: 1.4.0\nappVersion: 2.0.0\ndescription: Demo chart\n",
		"port: 8080\n",
		`{"type":"object","properties":{"port":{"type":"integer"}}}`,
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/charts/index.yaml":
			_, _ = w.Write([]byte(`apiVersion: v1
entries:
  demo:
    - name: demo
      version: 1.3.0
      urls:
        - ` + srv.URL + `/downloads/demo-1.3.0.tgz
    - name: demo
      version: 1.4.0
      appVersion: 2.0.0
      urls:
        - packages/demo-1.4.0.tgz
`))
		case "/charts/packages/demo-1.4.0.tgz":
			_, _ = w.Write(tgz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := helmrepo.NewClient(helmrepo.WithCache(nil))
	repoURL := srv.URL + "/charts"

	list, err := client.ListCharts(context.Background(), repoURL)
	if err != nil {
		t.Fatalf("ListCharts error: %v", err)
	}
	if len(list) != 1 || list[0].Version != "1.4.0" {
		t.Fatalf("unexpected ListCharts result: %+v", list)
	}

	meta, err := client.LoadChart(context.Background(), repoURL, "demo", "")
	if err != nil {
		t.Fatalf("LoadChart error: %v", err)
	}
	if meta.Source.Kind != ir.SourceHelmRepo || meta.Version != "1.4.0" || !meta.HasValuesSchema {
		t.Fatalf("unexpected ChartMetadata: %+v", meta)
	}
	if meta.DefaultValuesYAML != "port: 8080\n" {
		t.Fatalf("unexpected DefaultValuesYAML: %q", meta.DefaultValuesYAML)
	}
}

func TestHelmRepoDigestVerification(t *testing.T) {
	tgz := buildChartArchiveBytes(
		t,
		"apiVersion: v2\nname: demo\nversion: 1.0.0\n",
		"port: 8080\n",
		"",
	)
	sum := sha256.Sum256(tgz)
	validDigest := "sha256:" + hex.EncodeToString(sum[:])
	badDigest := "sha256:" + strings.Repeat("0", 64)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good/index.yaml":
			_, _ = w.Write([]byte("apiVersion: v1\nentries:\n  demo:\n    - name: demo\n      version: 1.0.0\n      digest: " + validDigest + "\n      urls:\n        - demo-1.0.0.tgz\n"))
		case "/bad/index.yaml":
			_, _ = w.Write([]byte("apiVersion: v1\nentries:\n  demo:\n    - name: demo\n      version: 1.0.0\n      digest: " + badDigest + "\n      urls:\n        - demo-1.0.0.tgz\n"))
		case "/good/demo-1.0.0.tgz", "/bad/demo-1.0.0.tgz":
			_, _ = w.Write(tgz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := helmrepo.NewClient(helmrepo.WithCache(nil))
	if _, err := client.LoadChart(context.Background(), srv.URL+"/good", "demo", "1.0.0"); err != nil {
		t.Fatalf("expected valid digest to succeed, got: %v", err)
	}
	if _, err := client.LoadChart(context.Background(), srv.URL+"/bad", "demo", "1.0.0"); err == nil {
		t.Fatalf("expected mismatched digest to fail")
	}
}

func TestHelmRepoRejectsDowngradeAndUnsafeSchemes(t *testing.T) {
	var httpsSrv *httptest.Server
	httpsSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/downgrade/index.yaml":
			_, _ = w.Write([]byte("apiVersion: v1\nentries:\n  demo:\n    - name: demo\n      version: 1.0.0\n      urls:\n        - http://insecure.example.com/demo-1.0.0.tgz\n"))
		case "/file/index.yaml":
			_, _ = w.Write([]byte("apiVersion: v1\nentries:\n  demo:\n    - name: demo\n      version: 1.0.0\n      urls:\n        - file:///etc/passwd\n"))
		case "/redirect/index.yaml":
			_, _ = w.Write([]byte("apiVersion: v1\nentries:\n  demo:\n    - name: demo\n      version: 1.0.0\n      urls:\n        - redirect.tgz\n"))
		case "/redirect/redirect.tgz":
			http.Redirect(w, r, "http://insecure.example.com/demo.tgz", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer httpsSrv.Close()

	hc := httpsSrv.Client()
	hc.CheckRedirect = sources.NoDowngradeCheckRedirect
	client := helmrepo.NewClient(helmrepo.WithHTTPClient(hc), helmrepo.WithCache(nil))

	if _, err := client.LoadChart(context.Background(), httpsSrv.URL+"/downgrade", "demo", "1.0.0"); err == nil {
		t.Fatalf("expected HTTPS-to-HTTP downgrade URL to be rejected")
	}
	if _, err := client.LoadChart(context.Background(), httpsSrv.URL+"/file", "demo", "1.0.0"); err == nil {
		t.Fatalf("expected file:// archive URL to be rejected")
	}
	if _, err := client.LoadChart(context.Background(), httpsSrv.URL+"/redirect", "demo", "1.0.0"); err == nil {
		t.Fatalf("expected HTTPS-to-HTTP redirect downgrade to be rejected")
	}
}

func TestHelmRepoAllowsDigestPinnedHTTPArchiveFromHTTPSIndex(t *testing.T) {
	tgz := buildChartArchiveBytes(t, "apiVersion: v2\nname: demo\nversion: 1.0.0\n", "port: 8080\n", "")
	sum := sha256.Sum256(tgz)
	digest := "sha256:" + hex.EncodeToString(sum[:])

	tampered := false
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tampered {
			_, _ = w.Write(append([]byte(nil), tgz[:len(tgz)-1]...))
			return
		}
		_, _ = w.Write(tgz)
	}))
	defer httpSrv.Close()

	httpsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("apiVersion: v1\nentries:\n  demo:\n    - name: demo\n      version: 1.0.0\n      digest: " + digest + "\n      urls:\n        - " + httpSrv.URL + "/demo-1.0.0.tgz\n"))
	}))
	defer httpsSrv.Close()

	hc := httpsSrv.Client()
	hc.CheckRedirect = sources.NoDowngradeCheckRedirect
	client := helmrepo.NewClient(helmrepo.WithHTTPClient(hc), helmrepo.WithCache(nil))

	if _, err := client.LoadChart(context.Background(), httpsSrv.URL, "demo", "1.0.0"); err != nil {
		t.Fatalf("expected digest-pinned http archive to load, got: %v", err)
	}
	tampered = true
	if _, err := client.LoadChart(context.Background(), httpsSrv.URL, "demo", "1.0.0"); err == nil {
		t.Fatalf("expected tampered http archive to fail digest verification")
	}
}
