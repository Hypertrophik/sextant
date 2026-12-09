package formats

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"sextant/internal/ir"
)

// InputLimits bounds a manifest directory walk. Zero fields mean "no limit" except
// MaxFileBytes, which always falls back to DefaultInputLimits.MaxFileBytes.
type InputLimits struct {
	// MaxFiles caps how many .yaml/.yml files are read.
	MaxFiles int
	// MaxFileBytes caps a single file's size.
	MaxFileBytes int64
	// MaxTotalBytes caps the combined size of all files read.
	MaxTotalBytes int64
}

// DefaultInputLimits applies to convert/template inputs, which are often third-party manifests.
var DefaultInputLimits = InputLimits{MaxFiles: 200, MaxFileBytes: 10 << 20}

// ErrNoInputFiles reports a directory walk that found no .yaml/.yml files.
var ErrNoInputFiles = errors.New("no .yaml or .yml files found")

// TooManyFilesError reports a directory walk that hit InputLimits.MaxFiles.
type TooManyFilesError struct {
	Dir   string
	Limit int
}

func (e *TooManyFilesError) Error() string {
	return fmt.Sprintf("directory %s exceeds maximum %d YAML files", e.Dir, e.Limit)
}

// WalkOptions configures WalkInputFiles.
type WalkOptions struct {
	Limits InputLimits
	// OnSymlink, when set, is called with the slash-separated root-relative path of every
	// symlink the walk skips.
	OnSymlink func(rel string)
}

// ReadInputFiles loads one YAML file or walks a directory recursively for .yaml/.yml manifests,
// skipping .git directories, symlinks, and oversized files, under DefaultInputLimits.
func ReadInputFiles(targetPath string) ([]ir.InputFile, error) {
	var files []ir.InputFile
	err := WalkInputFiles(targetPath, WalkOptions{Limits: DefaultInputLimits}, func(f ir.InputFile) error {
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].Path < files[j].Path
	})
	return files, nil
}

// WalkInputFiles streams one YAML file, or every .yaml/.yml file under a directory in lexical
// order, to fn without holding all contents in memory. It skips .git directories and symlinks
// and returns ErrNoInputFiles (wrapped) when nothing matched.
func WalkInputFiles(targetPath string, opts WalkOptions, fn func(ir.InputFile) error) error {
	lim := opts.Limits
	if lim.MaxFileBytes <= 0 {
		lim.MaxFileBytes = DefaultInputLimits.MaxFileBytes
	}
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" {
		return fmt.Errorf("input path is required")
	}

	info, err := os.Lstat(trimmed)
	if err != nil {
		return fmt.Errorf("stat %s: %w", trimmed, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to follow symlink %s", trimmed)
	}

	if !info.IsDir() {
		if info.Size() > lim.MaxFileBytes {
			return fmt.Errorf("input file %s exceeds %d byte limit", trimmed, lim.MaxFileBytes)
		}
		raw, err := os.ReadFile(trimmed)
		if err != nil {
			return fmt.Errorf("read %s: %w", trimmed, err)
		}
		return fn(ir.InputFile{Path: filepath.Base(trimmed), Content: raw})
	}

	count := 0
	var total int64
	err = filepath.WalkDir(trimmed, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, relErr := filepath.Rel(trimmed, path)
		if relErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			if opts.OnSymlink != nil {
				opts.OnSymlink(rel)
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext != ".yaml" && ext != ".yml" {
			return nil
		}
		if lim.MaxFiles > 0 && count >= lim.MaxFiles {
			return &TooManyFilesError{Dir: trimmed, Limit: lim.MaxFiles}
		}
		fi, statErr := d.Info()
		if statErr != nil {
			return statErr
		}
		if fi.Size() > lim.MaxFileBytes {
			return fmt.Errorf("input file %s exceeds %d byte limit", path, lim.MaxFileBytes)
		}
		if lim.MaxTotalBytes > 0 && total+fi.Size() > lim.MaxTotalBytes {
			return fmt.Errorf("directory %s exceeds %d total YAML bytes", trimmed, lim.MaxTotalBytes)
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("read %s: %w", path, readErr)
		}
		count++
		total += int64(len(raw))
		return fn(ir.InputFile{Path: rel, Content: raw})
	})
	if err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("%w in %s", ErrNoInputFiles, trimmed)
	}
	return nil
}

// ResolveManifestLocalPath resolves a chart path taken from a parsed manifest (e.g. Fleet
// helm.chart) against the directory holding the input manifests, the same way Fleet
// resolves it against the bundle. Absolute paths and paths that climb out of that
// directory are rejected, so a third-party manifest cannot point the renderer at an
// arbitrary chart elsewhere on disk.
func ResolveManifestLocalPath(fromPath, chartPath string) (string, error) {
	base := strings.TrimSpace(fromPath)
	info, err := os.Stat(base)
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", base, err)
	}
	if !info.IsDir() {
		base = filepath.Dir(base)
	}
	rel := filepath.FromSlash(strings.TrimSpace(chartPath))
	if rel == "" {
		rel = "."
	}
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("manifest local chart path %q must be relative to %s and stay inside it", chartPath, base)
	}
	return filepath.Join(base, rel), nil
}
