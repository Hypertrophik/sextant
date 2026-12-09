package export_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sextant/internal/export"
	"sextant/internal/ir"
)

func TestWriteFilesAndOverwriteGuard(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	files := []ir.GeneratedFile{
		{Path: "helmrelease.yaml", Content: "kind: HelmRelease\n"},
		{Path: "nested/kustomization.yaml", Content: "kind: Kustomization\n"},
	}

	reports, err := export.WriteFiles(dir, files, false)
	if err != nil {
		t.Fatalf("initial WriteFiles failed: %v", err)
	}
	if len(reports) != 2 {
		t.Fatalf("expected 2 write reports, got %d", len(reports))
	}

	if _, err := export.WriteFiles(dir, files, false); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("expected overwrite error, got: %v", err)
	}

	files[0].Content = "kind: HelmRelease\nupdated: true\n"
	if _, err := export.WriteFiles(dir, files, true); err != nil {
		t.Fatalf("WriteFiles with overwrite=true failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "helmrelease.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != files[0].Content {
		t.Fatalf("unexpected overwritten content: %q", string(got))
	}
}

func TestWriteFilesRejectsUnsafePathsAndSymlinks(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "../escape.yaml", "/etc/passwd"} {
		if _, err := export.WriteFiles(t.TempDir(), []ir.GeneratedFile{{Path: bad, Content: "x"}}, false); err == nil {
			t.Fatalf("expected unsafe path %q to be rejected", bad)
		}
	}

	outsideDir := t.TempDir()
	outDir := t.TempDir()

	// Dangling symlink pointing outside outputDir must fail even when overwrite=false or overwrite=true.
	danglingTarget := filepath.Join(outsideDir, "pwned.txt")
	danglingLink := filepath.Join(outDir, "dangling.yaml")
	if err := os.Symlink(danglingTarget, danglingLink); err != nil {
		t.Fatal(err)
	}
	for _, overwrite := range []bool{false, true} {
		if _, err := export.WriteFiles(outDir, []ir.GeneratedFile{{Path: "dangling.yaml", Content: "evil"}}, overwrite); err == nil {
			t.Fatalf("expected dangling symlink write (overwrite=%v) to fail", overwrite)
		}
		if _, statErr := os.Stat(danglingTarget); !os.IsNotExist(statErr) {
			t.Fatalf("dangling symlink target %s should not exist", danglingTarget)
		}
	}

	// Existing symlink pointing to an existing outside file must fail even with overwrite=true.
	existingTarget := filepath.Join(outsideDir, "existing.txt")
	if err := os.WriteFile(existingTarget, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	existingLink := filepath.Join(outDir, "existing-link.yaml")
	if err := os.Symlink(existingTarget, existingLink); err != nil {
		t.Fatal(err)
	}
	if _, err := export.WriteFiles(outDir, []ir.GeneratedFile{{Path: "existing-link.yaml", Content: "overwritten"}}, true); err == nil {
		t.Fatalf("expected symlink overwrite to fail")
	}
	got, err := os.ReadFile(existingTarget)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "original" {
		t.Fatalf("outside target was modified via symlink: %q", string(got))
	}
}

func TestWriteFilesOverwriteReplacesHardLinkInsteadOfWritingThrough(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "out")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside.txt")
	if err := os.WriteFile(outside, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(dir, "helmrelease.yaml")); err != nil {
		t.Skipf("hard links unsupported: %v", err)
	}

	files := []ir.GeneratedFile{{Path: "helmrelease.yaml", Content: "kind: HelmRelease\n"}}
	if _, err := export.WriteFiles(dir, files, true); err != nil {
		t.Fatalf("overwrite failed: %v", err)
	}
	if got, _ := os.ReadFile(outside); string(got) != "original\n" {
		t.Fatalf("overwrite wrote through hard link to file outside output dir: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "helmrelease.yaml")); string(got) != "kind: HelmRelease\n" {
		t.Fatalf("unexpected output content: %q", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("expected no leftover temp files, got %d entries", len(entries))
	}
}
