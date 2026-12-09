package yamlutil

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// SplitYAMLDocuments decodes every non-empty YAML mapping document in content (including
// multi-document streams separated by ---) and normalizes nested maps to string-keyed maps.
func SplitYAMLDocuments(content []byte) ([]map[string]any, error) {
	dec := yaml.NewDecoder(bytes.NewReader(content))
	var docs []map[string]any
	for {
		var raw any
		err := dec.Decode(&raw)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("decode yaml: %w", err)
		}
		if raw == nil {
			continue
		}
		norm := NormalizeValue(raw)
		m, ok := norm.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected YAML mapping document, got %T", raw)
		}
		if len(m) > 0 {
			docs = append(docs, m)
		}
	}
	return docs, nil
}

// NormalizeValue converts any map[any]any YAML trees recursively into map[string]any.
func NormalizeValue(val any) any {
	switch typed := val.(type) {
	case map[any]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[fmt.Sprint(k)] = NormalizeValue(v)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = NormalizeValue(v)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, v := range typed {
			out[i] = NormalizeValue(v)
		}
		return out
	default:
		return val
	}
}

// DurationStringFromSeconds formats whole seconds into a compact Go duration string (e.g. "5m", "1m30s").
func DurationStringFromSeconds(sec int) string {
	if sec <= 0 {
		return ""
	}
	d := time.Duration(sec) * time.Second
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// GetMap returns a nested string-keyed map at key if present.
func GetMap(m map[string]any, key string) (map[string]any, bool) {
	if m == nil {
		return nil, false
	}
	v, ok := m[key].(map[string]any)
	return v, ok
}

// GetString returns the trimmed string value at key if present and string-typed.
func GetString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, ok := m[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

// GetBool returns the boolean value at key and whether it was explicitly set as a bool.
func GetBool(m map[string]any, key string) (bool, bool) {
	if m == nil {
		return false, false
	}
	b, ok := m[key].(bool)
	return b, ok
}

// GetInt returns an integer value at key (handling int, int64, uint64, float64).
func GetInt(m map[string]any, key string) (int, bool) {
	if m == nil {
		return 0, false
	}
	switch v := m[key].(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case uint64:
		return int(v), true
	case float64:
		return int(v), true
	default:
		return 0, false
	}
}

// GetSlice returns a slice at key if present.
func GetSlice(m map[string]any, key string) []any {
	if m == nil {
		return nil
	}
	s, _ := m[key].([]any)
	return s
}

// GetStringSlice returns a slice of strings at key if present.
func GetStringSlice(m map[string]any, key string) []string {
	raw := GetSlice(m, key)
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// GetStringMap returns a map[string]string at key if present.
func GetStringMap(m map[string]any, key string) map[string]string {
	sub, ok := GetMap(m, key)
	if !ok || len(sub) == 0 {
		return nil
	}
	out := make(map[string]string, len(sub))
	for k, v := range sub {
		if v != nil {
			out[k] = fmt.Sprint(v)
		}
	}
	return out
}
