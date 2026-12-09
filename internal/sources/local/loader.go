package local

import (
	"fmt"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"

	"sextant/internal/ir"
	"sextant/internal/sources"
)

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

func loadDir(dir string) (*sources.ArchiveContents, error) {
	chartPath := filepath.Join(dir, "Chart.yaml")
	rawChart, err := os.ReadFile(chartPath)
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
	if b, err := os.ReadFile(filepath.Join(dir, "values.yaml")); err == nil {
		out.ValuesYAML = string(b)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "values.schema.json")); err == nil {
		out.ValuesSchemaJSON = string(b)
	}
	for _, readmeName := range []string{"README.md", "readme.md"} {
		if b, err := os.ReadFile(filepath.Join(dir, readmeName)); err == nil {
			out.Readme = string(b)
			break
		}
	}
	return out, nil
}
