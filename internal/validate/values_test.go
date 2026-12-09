package validate_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sextant/internal/validate"
)

func TestValidateValuesAgainstSchema(t *testing.T) {
	schema := `{
		"$schema": "http://json-schema.org/draft-07/schema#",
		"type": "object",
		"required": ["image", "replicas"],
		"properties": {
			"replicas": {"type": "integer", "minimum": 1},
			"image": {
				"type": "object",
				"required": ["repository"],
				"properties": {
					"repository": {"type": "string"}
				}
			}
		}
	}`

	defaults := "replicas: 1\nimage:\n  repository: ghcr.io/example/app\n"

	// Partial override relies on defaults for required "image".
	if errs := validate.ValidateEffectiveValues(defaults, map[string]any{"replicas": 3}, schema); len(errs) > 0 {
		t.Fatalf("expected valid effective values, got %v", errs)
	}

	// Invalid override (replicas = 0 violates minimum: 1) should fail cleanly.
	if errs := validate.ValidateEffectiveValues(defaults, map[string]any{"replicas": 0}, schema); len(errs) == 0 {
		t.Fatalf("expected validation error for replicas=0")
	}

	// Empty schema is a no-op.
	if errs := validate.ValidateValuesAgainstSchema(map[string]any{"anything": true}, ""); len(errs) > 0 {
		t.Fatalf("expected nil errors when schema is empty, got %v", errs)
	}
}

func TestValidateValuesBlocksExternalFileLoader(t *testing.T) {
	secretFile := filepath.Join(t.TempDir(), "secret.json")
	if err := os.WriteFile(secretFile, []byte(`{"type":"string","const":"leaked-secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	refSchema := `{"$schema":"http://json-schema.org/draft-07/schema#","$ref":"file://` + secretFile + `"}`
	errs := validate.ValidateValuesAgainstSchema(map[string]any{"foo": "bar"}, refSchema)
	if len(errs) == 0 || !strings.Contains(errs[0].Message, "no URLLoader set") {
		t.Fatalf("expected external file:// $ref to be blocked with no URLLoader set, got: %v", errs)
	}

	metaSchema := `{"$schema":"file://` + secretFile + `","type":"object"}`
	errs = validate.ValidateValuesAgainstSchema(map[string]any{"foo": "bar"}, metaSchema)
	if len(errs) == 0 || !strings.Contains(errs[0].Message, "no URLLoader set") {
		t.Fatalf("expected external file:// $schema to be blocked with no URLLoader set, got: %v", errs)
	}

	// Internal JSON pointer $defs references must still work offline.
	internalRefSchema := `{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"$defs": {"port": {"type": "integer", "minimum": 1}},
		"type": "object",
		"properties": {"port": {"$ref": "#/$defs/port"}}
	}`
	if errs := validate.ValidateValuesAgainstSchema(map[string]any{"port": 8080}, internalRefSchema); len(errs) > 0 {
		t.Fatalf("expected internal $defs $ref to succeed, got: %v", errs)
	}
	if errs := validate.ValidateValuesAgainstSchema(map[string]any{"port": 0}, internalRefSchema); len(errs) == 0 {
		t.Fatalf("expected internal $defs $ref constraint to reject port=0")
	}
}

func TestValidationErrorStringStripsTerminalEscapes(t *testing.T) {
	ve := validate.ValidationError{File: "values.yaml", Path: "/a", Message: "bad \x1b]0;pwned\x07value\x1b[31m"}
	got := ve.String()
	if strings.ContainsRune(got, 0x1b) || strings.ContainsRune(got, 0x07) {
		t.Fatalf("expected escape sequences stripped, got %q", got)
	}
	if got != "values.yaml:/a: bad value" {
		t.Fatalf("unexpected sanitized string %q", got)
	}
}
