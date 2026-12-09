package local_test

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"sextant/internal/ir"
	"sextant/internal/sources/local"
)

func TestLocalLoadDirAndTgz(t *testing.T) {
	dir := t.TempDir()
	chartDir := filepath.Join(dir, "mychart")
	if err := os.MkdirAll(chartDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte("apiVersion: v2\nname: mychart\nversion: 0.3.0\nappVersion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "values.yaml"), []byte("enabled: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "values.schema.json"), []byte(`{"type":"object"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	meta, err := local.Load(chartDir)
	if err != nil {
		t.Fatalf("local.Load(dir) error: %v", err)
	}
	if meta.Source.Kind != ir.SourceLocal || meta.Name != "mychart" || meta.Version != "0.3.0" || !meta.HasValuesSchema {
		t.Fatalf("unexpected dir metadata: %+v", meta)
	}

	tgzPath := filepath.Join(dir, "mychart-0.3.0.tgz")
	f, err := os.Create(tgzPath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, rel := range []string{"Chart.yaml", "values.yaml", "values.schema.json"} {
		data, _ := os.ReadFile(filepath.Join(chartDir, rel))
		if err := tw.WriteHeader(&tar.Header{Name: "mychart/" + rel, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	_ = f.Close()

	metaTgz, err := local.Load(tgzPath)
	if err != nil {
		t.Fatalf("local.Load(tgz) error: %v", err)
	}
	if metaTgz.Name != "mychart" || metaTgz.DefaultValuesYAML != "enabled: true\n" {
		t.Fatalf("unexpected tgz metadata: %+v", metaTgz)
	}

	emptyDir := t.TempDir()
	if _, err := local.Load(emptyDir); err == nil {
		t.Fatalf("expected error for directory missing Chart.yaml")
	}
}

func TestLocalLoadDirRejectsSymlinks(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside.yaml")
	if err := os.WriteFile(outside, []byte("secret: leaked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	chartDir := filepath.Join(dir, "chart")
	if err := os.MkdirAll(chartDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte("apiVersion: v2\nname: symtest\nversion: 0.1.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(chartDir, "values.yaml")); err != nil {
		t.Fatal(err)
	}

	meta, err := local.Load(chartDir)
	if err != nil {
		t.Fatalf("local.Load error: %v", err)
	}
	if meta.DefaultValuesYAML != "" {
		t.Fatalf("expected symlinked values.yaml to be skipped, got %q", meta.DefaultValuesYAML)
	}

	if err := os.Remove(filepath.Join(chartDir, "Chart.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(chartDir, "Chart.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := local.Load(chartDir); err == nil {
		t.Fatalf("expected symlinked Chart.yaml to fail")
	}
}
