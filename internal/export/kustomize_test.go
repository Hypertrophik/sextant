package export_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sextant/internal/export"
)

func TestFindAndRegisterInParentKustomization(t *testing.T) {
	root := t.TempDir()
	parentFile := filepath.Join(root, "kustomization.yaml")
	initial := "# Keep this comment\napiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ingress-nginx\n"
	if err := os.WriteFile(parentFile, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	childDir := filepath.Join(root, "podinfo")
	foundPath, ok := export.FindParentKustomization(childDir)
	if !ok || foundPath != parentFile {
		t.Fatalf("expected parent kustomization %q, got ok=%v path=%q", parentFile, ok, foundPath)
	}

	added, err := export.RegisterInParentKustomization(foundPath, "podinfo")
	if err != nil || !added {
		t.Fatalf("expected added=true, err=nil; got added=%v err=%v", added, err)
	}

	raw, err := os.ReadFile(parentFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# Keep this comment") || !strings.Contains(string(raw), "- podinfo") {
		t.Fatalf("expected preserved comment and appended child resource:\n%s", string(raw))
	}

	// Second call must be idempotent.
	addedAgain, err := export.RegisterInParentKustomization(foundPath, "./podinfo")
	if err != nil || addedAgain {
		t.Fatalf("expected idempotent no-op, got added=%v err=%v", addedAgain, err)
	}
}

func TestRegisterInParentKustomizationRejectsSymlinkAndHardlink(t *testing.T) {
	tmp := t.TempDir()
	outsideContent := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - keep\n"

	// 1. Symlinked parent kustomization.yaml must be ignored by FindParentKustomization and rejected by RegisterInParentKustomization.
	symDir := filepath.Join(tmp, "sym-parent")
	if err := os.MkdirAll(symDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideSymTarget := filepath.Join(tmp, "outside-sym.yaml")
	if err := os.WriteFile(outsideSymTarget, []byte(outsideContent), 0o644); err != nil {
		t.Fatal(err)
	}
	symKust := filepath.Join(symDir, "kustomization.yaml")
	if err := os.Symlink(outsideSymTarget, symKust); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if _, found := export.FindParentKustomization(filepath.Join(symDir, "app")); found {
		t.Fatalf("expected FindParentKustomization to reject symlinked kustomization.yaml")
	}
	if _, err := export.RegisterInParentKustomization(symKust, "app"); err == nil {
		t.Fatalf("expected RegisterInParentKustomization to reject symlink")
	}
	gotSymTarget, err := os.ReadFile(outsideSymTarget)
	if err != nil || string(gotSymTarget) != outsideContent {
		t.Fatalf("outside symlink target was modified: err=%v content=%q", err, string(gotSymTarget))
	}

	// 2. Hardlinked parent kustomization.yaml must be replaced atomically without modifying the outside target.
	hlDir := filepath.Join(tmp, "hl-parent")
	if err := os.MkdirAll(hlDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideHLTarget := filepath.Join(tmp, "outside-hl.yaml")
	if err := os.WriteFile(outsideHLTarget, []byte(outsideContent), 0o644); err != nil {
		t.Fatal(err)
	}
	hlKust := filepath.Join(hlDir, "kustomization.yaml")
	if err := os.Link(outsideHLTarget, hlKust); err != nil {
		t.Skipf("hardlinks unsupported: %v", err)
	}
	added, err := export.RegisterInParentKustomization(hlKust, "app")
	if err != nil || !added {
		t.Fatalf("expected RegisterInParentKustomization to succeed on regular file, got added=%v err=%v", added, err)
	}
	gotHLTarget, err := os.ReadFile(outsideHLTarget)
	if err != nil || string(gotHLTarget) != outsideContent {
		t.Fatalf("hardlink target outside directory was modified:\n%s", string(gotHLTarget))
	}
	gotHLKust, err := os.ReadFile(hlKust)
	if err != nil || !strings.Contains(string(gotHLKust), "app") {
		t.Fatalf("expected updated kustomization.yaml to contain app, got:\n%s", string(gotHLKust))
	}
}
