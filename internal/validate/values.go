package validate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"

	"sextant/internal/ir"
)

// ValidateValuesAgainstSchema validates a Helm values map against a raw values.schema.json string.
func ValidateValuesAgainstSchema(values map[string]any, schemaJSON string) []ValidationError {
	if strings.TrimSpace(schemaJSON) == "" {
		return nil
	}

	decodedSchema, err := jsonschema.UnmarshalJSON(strings.NewReader(schemaJSON))
	if err != nil {
		return []ValidationError{{Message: fmt.Sprintf("parse values.schema.json: %v", err)}}
	}

	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(nil)
	const schemaURI = "embedded://helm-chart/values.schema.json"
	if err := compiler.AddResource(schemaURI, decodedSchema); err != nil {
		return []ValidationError{{Message: fmt.Sprintf("register values.schema.json: %v", err)}}
	}
	compiled, err := compiler.Compile(schemaURI)
	if err != nil {
		return []ValidationError{{Message: fmt.Sprintf("compile values.schema.json: %v", err)}}
	}

	normalized := normalizeYAMLValue(values)
	if normalized == nil {
		normalized = map[string]any{}
	}
	jsonBytes, err := json.Marshal(normalized)
	if err != nil {
		return []ValidationError{{Message: fmt.Sprintf("marshal values to JSON: %v", err)}}
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(jsonBytes))
	if err != nil {
		return []ValidationError{{Message: fmt.Sprintf("decode values JSON: %v", err)}}
	}

	if err := compiled.Validate(instance); err != nil {
		return formatSchemaErrors("values.yaml", err)
	}
	return nil
}

// ValidateEffectiveValues merges user overrides on top of chart default values.yaml and validates
// the resulting configuration against schemaJSON so partial overrides do not trigger false missing-required errors.
func ValidateEffectiveValues(defaultValuesYAML string, overrides map[string]any, schemaJSON string) []ValidationError {
	if strings.TrimSpace(schemaJSON) == "" {
		return nil
	}
	effective := map[string]any{}
	if strings.TrimSpace(defaultValuesYAML) != "" {
		var defaults map[string]any
		if err := yaml.Unmarshal([]byte(defaultValuesYAML), &defaults); err != nil {
			return []ValidationError{{File: "values.yaml", Message: fmt.Sprintf("parse chart default values.yaml: %v", err)}}
		}
		if defaults != nil {
			effective = ir.DeepMergeMaps(effective, defaults)
		}
	}
	if len(overrides) > 0 {
		effective = ir.DeepMergeMaps(effective, overrides)
	}
	return ValidateValuesAgainstSchema(effective, schemaJSON)
}
