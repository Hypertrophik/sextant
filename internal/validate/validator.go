package validate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"

	"sextant/internal/ir"
	"sextant/internal/sources"
	"sextant/schemas"
)

// ValidationError describes a schema or structural validation failure for a YAML document.
type ValidationError struct {
	File    string `json:"file,omitempty"`
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

// String formats the error for display. Messages and paths can echo content from
// untrusted charts or schemas, so terminal control sequences are stripped.
func (e ValidationError) String() string {
	return sources.SanitizeTerminalText(e.rawString(), false)
}

func (e ValidationError) rawString() string {
	loc := e.File
	if e.Path != "" {
		if loc != "" {
			loc += ":" + e.Path
		} else {
			loc = e.Path
		}
	}
	if loc == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", loc, e.Message)
}

type schemaExpectation struct {
	file       string
	apiVersion string
	kind       string
}

var schemaCatalog = map[string]schemaExpectation{
	"flux_helmrelease_v2": {
		file:       "data/flux_helmrelease_v2.json",
		apiVersion: "helm.toolkit.fluxcd.io/v2",
		kind:       "HelmRelease",
	},
	"flux_helmrepository_v1": {
		file:       "data/flux_helmrepository_v1.json",
		apiVersion: "source.toolkit.fluxcd.io/v1",
		kind:       "HelmRepository",
	},
	"flux_ocirepository_v1": {
		file:       "data/flux_ocirepository_v1.json",
		apiVersion: "source.toolkit.fluxcd.io/v1",
		kind:       "OCIRepository",
	},
	"flux_gitrepository_v1": {
		file:       "data/flux_gitrepository_v1.json",
		apiVersion: "source.toolkit.fluxcd.io/v1",
		kind:       "GitRepository",
	},
	"flux_kustomization_v1": {
		file:       "data/flux_kustomization_v1.json",
		apiVersion: "kustomize.toolkit.fluxcd.io/v1",
		kind:       "Kustomization",
	},
	"argo_application_v1alpha1": {
		file:       "data/argo_application_v1alpha1.json",
		apiVersion: "argoproj.io/v1alpha1",
		kind:       "Application",
	},
	"argo_applicationset_v1alpha1": {
		file:       "data/argo_applicationset_v1alpha1.json",
		apiVersion: "argoproj.io/v1alpha1",
		kind:       "ApplicationSet",
	},
	"fleet_fleetyaml": {
		file: "data/fleet_fleetyaml.json",
	},
	"fleet_gitrepo_v1alpha1": {
		file:       "data/fleet_gitrepo_v1alpha1.json",
		apiVersion: "fleet.cattle.io/v1alpha1",
		kind:       "GitRepo",
	},
	"fleet_helmop_v1alpha1": {
		file:       "data/fleet_helmop_v1alpha1.json",
		apiVersion: "fleet.cattle.io/v1alpha1",
		kind:       "HelmOp",
	},
	"kustomization_v1beta1": {
		file:       "data/kustomization_v1beta1.json",
		apiVersion: "kustomize.config.k8s.io/v1beta1",
		kind:       "Kustomization",
	},
}

// Validator compiles embedded CRD JSON schemas once and validates YAML manifests offline.
type Validator struct {
	once    sync.Once
	initErr error
	schemas map[string]*jsonschema.Schema
}

var defaultValidator = &Validator{}

// Default returns the shared offline schema validator instance.
func Default() *Validator {
	return defaultValidator
}

func (v *Validator) init() {
	v.once.Do(func() {
		v.schemas = make(map[string]*jsonschema.Schema, len(schemaCatalog))
		compiler := jsonschema.NewCompiler()
		compiler.UseLoader(nil)
		for key, meta := range schemaCatalog {
			raw, err := schemas.FS.ReadFile(meta.file)
			if err != nil {
				v.initErr = fmt.Errorf("read embedded schema %s: %w", meta.file, err)
				return
			}
			decoded, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
			if err != nil {
				v.initErr = fmt.Errorf("unmarshal embedded schema %s: %w", meta.file, err)
				return
			}
			uri := "embedded://sextant/" + meta.file
			if err := compiler.AddResource(uri, decoded); err != nil {
				v.initErr = fmt.Errorf("register schema %s: %w", meta.file, err)
				return
			}
			compiled, err := compiler.Compile(uri)
			if err != nil {
				v.initErr = fmt.Errorf("compile schema %s: %w", meta.file, err)
				return
			}
			v.schemas[key] = compiled
		}
	})
}

// SchemaKeys returns all known embedded schema keys in sorted order.
func SchemaKeys() []string {
	keys := make([]string, 0, len(schemaCatalog))
	for k := range schemaCatalog {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ValidateYAML validates a single YAML document against the specified embedded schemaKey.
func (v *Validator) ValidateYAML(content string, schemaKey string) []ValidationError {
	v.init()
	if v.initErr != nil {
		return []ValidationError{{Message: v.initErr.Error()}}
	}
	if schemaKey == "" {
		return nil
	}
	schema, ok := v.schemas[schemaKey]
	if !ok {
		return []ValidationError{{Message: fmt.Sprintf("unknown schema key %q", schemaKey)}}
	}

	var doc any
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return []ValidationError{{Message: fmt.Sprintf("invalid YAML: %v", err)}}
	}
	return v.validateDecodedDoc(doc, "", schemaKey, schema)
}

func (v *Validator) validateDecodedDoc(doc any, file string, schemaKey string, schema *jsonschema.Schema) []ValidationError {
	normalized := normalizeYAMLValue(doc)
	docMap, ok := normalized.(map[string]any)
	if !ok {
		return []ValidationError{{File: file, Message: "YAML document must be an object"}}
	}

	meta := schemaCatalog[schemaKey]
	if meta.apiVersion != "" {
		if got, _ := docMap["apiVersion"].(string); got != meta.apiVersion {
			return []ValidationError{{
				File:    file,
				Path:    "/apiVersion",
				Message: fmt.Sprintf("expected apiVersion %q, got %q", meta.apiVersion, got),
			}}
		}
	}
	if meta.kind != "" {
		if got, _ := docMap["kind"].(string); got != meta.kind {
			return []ValidationError{{
				File:    file,
				Path:    "/kind",
				Message: fmt.Sprintf("expected kind %q, got %q", meta.kind, got),
			}}
		}
	}

	jsonBytes, err := json.Marshal(normalized)
	if err != nil {
		return []ValidationError{{File: file, Message: fmt.Sprintf("marshal document to JSON: %v", err)}}
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(jsonBytes))
	if err != nil {
		return []ValidationError{{File: file, Message: fmt.Sprintf("decode JSON instance: %v", err)}}
	}

	if err := schema.Validate(instance); err != nil {
		return formatSchemaErrors(file, err)
	}
	return nil
}

// ValidateResult validates all generated files in a RenderResult that specify a SchemaKey.
func (v *Validator) ValidateResult(res *ir.RenderResult) []ValidationError {
	if res == nil {
		return nil
	}
	var errs []ValidationError
	for _, f := range res.Files {
		if f.SchemaKey == "" {
			continue
		}
		fileErrs := v.ValidateYAML(f.Content, f.SchemaKey)
		for i := range fileErrs {
			fileErrs[i].File = f.Path
		}
		errs = append(errs, fileErrs...)
	}
	return errs
}

// DetectSchemaKey infers the embedded schemaKey from filename (`fleet.yaml`) or apiVersion/kind.
func DetectSchemaKey(yamlContent string, filename string) string {
	if filepath.Base(filename) == "fleet.yaml" {
		return "fleet_fleetyaml"
	}
	var header struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
	}
	if err := yaml.Unmarshal([]byte(yamlContent), &header); err != nil {
		return ""
	}
	for key, meta := range schemaCatalog {
		if meta.apiVersion != "" && meta.apiVersion == header.APIVersion && meta.kind == header.Kind {
			return key
		}
	}
	return ""
}

// FileValidationReport summarizes validation of a single file on disk.
type FileValidationReport struct {
	Path       string
	Documents  int
	SchemaKeys []string
	Skipped    bool
	Errors     []ValidationError
}

// ValidateFile validates every YAML document in a file (including multi-doc YAML separated by ---).
func (v *Validator) ValidateFile(path string) (FileValidationReport, error) {
	v.init()
	report := FileValidationReport{Path: path}
	if v.initErr != nil {
		return report, v.initErr
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return report, err
	}

	dec := yaml.NewDecoder(bytes.NewReader(raw))
	docIdx := 0
	for {
		var doc any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			report.Errors = append(report.Errors, ValidationError{
				File:    path,
				Message: fmt.Sprintf("YAML parse error in document %d: %v", docIdx+1, err),
			})
			return report, nil
		}
		if doc == nil {
			continue
		}
		docIdx++

		normalized := normalizeYAMLValue(doc)
		schemaKey := detectSchemaKeyFromDoc(normalized, path)
		if schemaKey == "" {
			continue
		}
		report.Documents++
		report.SchemaKeys = append(report.SchemaKeys, schemaKey)
		schema := v.schemas[schemaKey]
		errs := v.validateDecodedDoc(normalized, path, schemaKey, schema)
		report.Errors = append(report.Errors, errs...)
	}

	if report.Documents == 0 && len(report.Errors) == 0 {
		report.Skipped = true
	}
	return report, nil
}

// ValidatePath validates a single YAML file or recursively walks a directory of YAML files.
func (v *Validator) ValidatePath(target string) ([]FileValidationReport, error) {
	info, err := os.Stat(target)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		rep, err := v.ValidateFile(target)
		if err != nil {
			return nil, err
		}
		return []FileValidationReport{rep}, nil
	}

	var reports []FileValidationReport
	err = filepath.WalkDir(target, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".yaml" && ext != ".yml" {
			return nil
		}
		rep, err := v.ValidateFile(path)
		if err != nil {
			return err
		}
		reports = append(reports, rep)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(reports, func(i, j int) bool {
		return reports[i].Path < reports[j].Path
	})
	return reports, nil
}

func detectSchemaKeyFromDoc(doc any, filename string) string {
	if filepath.Base(filename) == "fleet.yaml" {
		return "fleet_fleetyaml"
	}
	m, ok := doc.(map[string]any)
	if !ok {
		return ""
	}
	apiVersion, _ := m["apiVersion"].(string)
	kind, _ := m["kind"].(string)
	for key, meta := range schemaCatalog {
		if meta.apiVersion != "" && meta.apiVersion == apiVersion && meta.kind == kind {
			return key
		}
	}
	return ""
}

func normalizeYAMLValue(val any) any {
	switch typed := val.(type) {
	case map[any]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[fmt.Sprint(k)] = normalizeYAMLValue(v)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = normalizeYAMLValue(v)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, v := range typed {
			out[i] = normalizeYAMLValue(v)
		}
		return out
	default:
		return val
	}
}

func formatSchemaErrors(file string, err error) []ValidationError {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []ValidationError{{File: file, Message: err.Error()}}
	}

	var out []ValidationError
	var collect func(u *jsonschema.OutputUnit)
	collect = func(u *jsonschema.OutputUnit) {
		if len(u.Errors) == 0 {
			loc := u.InstanceLocation
			if loc == "/" {
				loc = ""
			}
			msg := ""
			if u.Error != nil && u.Error.Kind != nil {
				msg = u.Error.String()
			}
			if msg == "" {
				msg = ve.Error()
			}
			out = append(out, ValidationError{
				File:    file,
				Path:    loc,
				Message: msg,
			})
			return
		}
		for i := range u.Errors {
			collect(&u.Errors[i])
		}
	}
	collect(ve.DetailedOutput())
	if len(out) == 0 {
		return []ValidationError{{File: file, Message: ve.Error()}}
	}
	return out
}
