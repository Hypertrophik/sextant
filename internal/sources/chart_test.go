package sources_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"reflect"
	"strings"
	"testing"

	"sextant/internal/sources"
)

func makeChartTgz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractChartArchiveIgnoresSubcharts(t *testing.T) {
	tgz := makeChartTgz(t, map[string]string{
		"demo/Chart.yaml":                      "apiVersion: v2\nname: demo\nversion: 1.2.3\nappVersion: 9.0.0\ndescription: root chart\n",
		"demo/values.yaml":                     "replicaCount: 2\n",
		"demo/values.schema.json":              `{"type":"object"}`,
		"demo/README.md":                       "# Demo\n",
		"demo/charts/redis/Chart.yaml":         "apiVersion: v2\nname: redis\nversion: 5.0.0\n",
		"demo/charts/redis/values.yaml":        "subchartOnly: true\n",
		"demo/charts/redis/values.schema.json": `{"type":"string"}`,
	})

	out, err := sources.ExtractChartArchive(bytes.NewReader(tgz))
	if err != nil {
		t.Fatalf("ExtractChartArchive error: %v", err)
	}
	if out.ChartYAML.Name != "demo" || out.ChartYAML.Version != "1.2.3" {
		t.Fatalf("unexpected ChartYAML (subchart leaked?): %+v", out.ChartYAML)
	}
	if out.ValuesYAML != "replicaCount: 2\n" {
		t.Fatalf("unexpected ValuesYAML: %q", out.ValuesYAML)
	}
	if out.ValuesSchemaJSON != `{"type":"object"}` {
		t.Fatalf("unexpected ValuesSchemaJSON: %q", out.ValuesSchemaJSON)
	}
	if out.Readme != "# Demo\n" {
		t.Fatalf("unexpected Readme: %q", out.Readme)
	}
}

func TestExtractChartArchiveMissingChartYAML(t *testing.T) {
	tgz := makeChartTgz(t, map[string]string{
		"demo/values.yaml": "foo: bar\n",
	})
	if _, err := sources.ExtractChartArchive(bytes.NewReader(tgz)); err == nil {
		t.Fatalf("expected error when Chart.yaml is missing")
	}
}

func TestSortVersionsDesc(t *testing.T) {
	got := []string{"1.2.0", "v1.10.0", "1.2.0-rc.1", "2.0.0", "latest", "1.2.1"}
	sources.SortVersionsDesc(got)
	want := []string{"2.0.0", "v1.10.0", "1.2.1", "1.2.0", "1.2.0-rc.1", "latest"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SortVersionsDesc = %v, want %v", got, want)
	}
}

func TestExtractChartArchiveRejectsDecompressionBomb(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	const bombSize = 101 << 20
	hdr := &tar.Header{
		Name: "demo/templates/bomb.yaml",
		Mode: 0o644,
		Size: bombSize,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	zeros := make([]byte, 1<<20)
	for range 101 {
		if _, err := tw.Write(zeros); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()

	_, err := sources.ExtractChartArchive(bytes.NewReader(buf.Bytes()))
	if err == nil || !strings.Contains(err.Error(), "decompressed chart archive exceeds") {
		t.Fatalf("expected decompression limit error, got: %v", err)
	}
}

func TestPickLatestStableVersion(t *testing.T) {
	if got := sources.PickLatestStableVersion([]string{"v1.22.0-alpha.0", "v1.21.3", "v1.21.2", "1.21.0-pre.5"}); got != "v1.21.3" {
		t.Fatalf("expected v1.21.3, got %q", got)
	}
	if got := sources.PickLatestStableVersion([]string{"1.4.0-rc1", "1.3.1", "1.3.0"}); got != "1.3.1" {
		t.Fatalf("expected 1.3.1, got %q", got)
	}
	if got := sources.PickLatestStableVersion([]string{"1.0.0-alpha.1", "1.0.0-rc.1"}); got != "1.0.0-rc.1" {
		t.Fatalf("expected prerelease fallback 1.0.0-rc.1, got %q", got)
	}
	if got := sources.PickLatestStableVersion(nil); got != "" {
		t.Fatalf("expected empty string, got %q", got)
	}
}
