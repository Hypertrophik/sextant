package local

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"

	"sextant/internal/ir"
	"sextant/internal/sources"
)

const maxLocalChartFileBytes = 10 << 20 // 10 MiB, matching ExtractChartArchive

// Load reads Helm chart metadata, default values, and values.schema.json from a local chart directory or .tgz archive.
func Load(path string) (*sources.ChartMetadata, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve path %q: %w", path, err)
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return nil, fmt.Errorf("stat %q: %w", absPath, err)
	}

	var archive *sources.ArchiveContents
	if info.IsDir() {
		archive, err = loadDir(absPath)
	} else {
		f, openErr := os.Open(absPath)
		if openErr != nil {
			return nil, fmt.Errorf("open chart archive %q: %w", absPath, openErr)
		}
		defer f.Close()
		archive, err = sources.ExtractChartArchive(f)
	}
	if err != nil {
		return nil, err
	}

	return &sources.ChartMetadata{
		Name:              archive.ChartYAML.Name,
		NormalizedName:    ir.ToDNS1123(archive.ChartYAML.Name),
		Version:           archive.ChartYAML.Version,
		AppVersion:        archive.ChartYAML.AppVersion,
		Description:       archive.ChartYAML.Description,
		HomeURL:           archive.ChartYAML.Home,
		Keywords:          archive.ChartYAML.Keywords,
		Deprecated:        archive.ChartYAML.Deprecated,
		Source: ir.ChartSource{
			Kind:      ir.SourceLocal,
			Chart:     archive.ChartYAML.Name,
			Version:   archive.ChartYAML.Version,
			LocalPath: absPath,
		},
		AvailableVersions: []sources.VersionInfo{{
			Version:    archive.ChartYAML.Version,
			AppVersion: archive.ChartYAML.AppVersion,
		}},
		DefaultValuesYAML: archive.ValuesYAML,
		ValuesSchemaJSON:  archive.ValuesSchemaJSON,
		HasValuesSchema:   archive.ValuesSchemaJSON != "",
		Readme:            archive.Readme,
	}, nil
}

func readRegularRootFile(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing to read non-regular file %q", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxLocalChartFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxLocalChartFileBytes {
		return nil, fmt.Errorf("file %q exceeds %d bytes limit", name, maxLocalChartFileBytes)
	}
	return b, nil
}

func loadDir(dir string) (*sources.ArchiveContents, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open chart directory %s: %w", dir, err)
	}
	defer root.Close()

	chartPath := filepath.Join(dir, "Chart.yaml")
	rawChart, err := readRegularRootFile(root, "Chart.yaml")
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", chartPath, err)
	}
	var chartYAML sources.ChartYAML
	if err := yaml.Unmarshal(rawChart, &chartYAML); err != nil {
		return nil, fmt.Errorf("parse %s: %w", chartPath, err)
	}
	if chartYAML.Name == "" {
		return nil, fmt.Errorf("invalid %s: missing name", chartPath)
	}

	out := &sources.ArchiveContents{ChartYAML: chartYAML}
	if b, err := readRegularRootFile(root, "values.yaml"); err == nil {
		out.ValuesYAML = string(b)
	}
	if b, err := readRegularRootFile(root, "values.schema.json"); err == nil {
		out.ValuesSchemaJSON = string(b)
	}
	for _, readmeName := range []string{"README.md", "readme.md"} {
		if b, err := readRegularRootFile(root, readmeName); err == nil {
			out.Readme = string(b)
			break
		}
	}
	return out, nil
}
