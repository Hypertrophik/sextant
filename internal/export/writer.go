package export

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"sextant/internal/ir"
)

// WriteReport records one file written to disk.
type WriteReport struct {
	Path  string
	Bytes int
}

// WriteFiles persists generated manifests into outputDir safely using os.OpenRoot,
// rejecting path traversal and symlinks. When overwrite is false, existing target
// files are checked before any writes occur.
func WriteFiles(outputDir string, files []ir.GeneratedFile, overwrite bool) ([]WriteReport, error) {
	if strings.TrimSpace(outputDir) == "" {
		return nil, fmt.Errorf("output directory is required")
	}

	cleanRels := make([]string, len(files))
	targets := make([]string, len(files))
	for i, f := range files {
		if strings.TrimSpace(f.Path) == "" {
			return nil, fmt.Errorf("unsafe output file path %q", f.Path)
		}
		cleanRel := filepath.Clean(f.Path)
		if cleanRel == "." || cleanRel == ".." ||
			filepath.IsAbs(cleanRel) ||
			filepath.VolumeName(cleanRel) != "" ||
			strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("unsafe output file path %q", f.Path)
		}
		cleanRels[i] = cleanRel
		targets[i] = filepath.Join(outputDir, cleanRel)
	}

	dirExisted := false
	if info, err := os.Stat(outputDir); err == nil {
		if !info.IsDir() {
			return nil, fmt.Errorf("output path %q is not a directory", outputDir)
		}
		dirExisted = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("stat output directory %s: %w", outputDir, err)
	}

	if !dirExisted {
		if err := os.MkdirAll(outputDir, 0o755); err != nil {
			return nil, fmt.Errorf("create output directory %s: %w", outputDir, err)
		}
	}

	root, err := os.OpenRoot(outputDir)
	if err != nil {
		return nil, fmt.Errorf("open output root %s: %w", outputDir, err)
	}
	defer root.Close()

	var conflicts []string
	for i, cleanRel := range cleanRels {
		fi, err := root.Lstat(cleanRel)
		if err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("refusing to write through symlink %s", targets[i])
			}
			if !overwrite {
				conflicts = append(conflicts, targets[i])
			}
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect output target %s: %w", targets[i], err)
		}
	}

	if len(conflicts) > 0 {
		return nil, fmt.Errorf("refusing to overwrite existing files (pass --overwrite to replace): %s", strings.Join(conflicts, ", "))
	}

	reports := make([]WriteReport, 0, len(files))
	for i, f := range files {
		cleanRel := cleanRels[i]
		target := targets[i]
		if dir := filepath.Dir(cleanRel); dir != "." {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create directory for %s: %w", target, err)
			}
		}

		if err := writeFile(root, cleanRel, []byte(f.Content), overwrite); err != nil {
			return nil, fmt.Errorf("write %s: %w", target, err)
		}
		reports = append(reports, WriteReport{
			Path:  target,
			Bytes: len(f.Content),
		})
	}
	return reports, nil
}

// FormatMultiDoc combines multiple generated files into a single multi-document YAML stream.
func FormatMultiDoc(files []ir.GeneratedFile) string {
	var b strings.Builder
	for i, f := range files {
		if i > 0 {
			b.WriteString("---\n")
		}
		b.WriteString("# File: ")
		b.WriteString(f.Path)
		b.WriteByte('\n')
		b.WriteString(f.Content)
		if !strings.HasSuffix(f.Content, "\n") {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// writeFile creates rel inside root. New files use O_EXCL so a file or symlink that
// appears after the conflict check is never followed or clobbered. Overwrites go
// through a temp file plus rename: the old directory entry is replaced rather than
// truncated in place, so a failed write leaves the previous file intact and a hard
// link to a file elsewhere is never written through.
func writeFile(root *os.Root, rel string, data []byte, overwrite bool) error {
	if !overwrite {
		return writeNew(root, rel, data)
	}
	tmp := filepath.Join(filepath.Dir(rel), "."+filepath.Base(rel)+".tmp-"+rand.Text())
	if err := writeNew(root, tmp, data); err != nil {
		return err
	}
	if err := root.Rename(tmp, rel); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return nil
}

func writeNew(root *os.Root, rel string, data []byte) error {
	file, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = root.Remove(rel)
		return err
	}
	if err := file.Close(); err != nil {
		_ = root.Remove(rel)
		return err
	}
	return nil
}
