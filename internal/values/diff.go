package values

import (
	"fmt"
	"maps"
	"reflect"
	"strconv"
	"strings"

	"sextant/internal/formats/yamlutil"
	"sextant/internal/ir"
)

// CurrentValue returns the active string display for entry (checking overrides first, then chart default)
// along with whether the entry currently has an override value set.
func CurrentValue(overrides map[string]any, entry Entry) (string, bool) {
	val, ok := getNested(overrides, entry.Path)
	if !ok {
		return entry.DefaultText, false
	}
	if entry.Kind == KindHostList {
		return formatHostListValue(val), true
	}
	if val == nil {
		return "", true
	}
	return fmt.Sprint(val), true
}

// ApplyOverride parses rawValue according to entry.Kind and returns an updated minimal-diff overrides map.
// If the parsed value equals the chart default (or empty host reset), the path and any empty parents are pruned.
func ApplyOverride(overrides map[string]any, entry Entry, rawValue string) (map[string]any, error) {
	trimmed := strings.TrimSpace(rawValue)
	var parsed any

	switch entry.Kind {
	case KindBool:
		b, err := strconv.ParseBool(strings.ToLower(trimmed))
		if err != nil {
			return nil, fmt.Errorf("expected boolean (true/false) for %s: %w", entry.Path, err)
		}
		parsed = b
	case KindInt:
		i, err := strconv.Atoi(trimmed)
		if err != nil {
			return nil, fmt.Errorf("expected integer for %s: %w", entry.Path, err)
		}
		parsed = i
	case KindFloat:
		f, err := strconv.ParseFloat(trimmed, 64)
		if err != nil {
			return nil, fmt.Errorf("expected number for %s: %w", entry.Path, err)
		}
		parsed = f
	case KindHostList:
		if trimmed == "" || trimmed == entry.DefaultText {
			return RemoveOverride(overrides, entry.Path), nil
		}
		parsed = buildHostListOverride(entry, trimmed)
	default:
		parsed = rawValue
	}

	if valuesEqual(parsed, entry.Default) {
		return RemoveOverride(overrides, entry.Path), nil
	}

	out := cloneMap(overrides)
	setNested(out, entry.Path, parsed)
	return out, nil
}

// RemoveOverride deletes dottedPath from overrides and prunes any resulting empty parent maps.
func RemoveOverride(overrides map[string]any, dottedPath string) map[string]any {
	if len(overrides) == 0 || strings.TrimSpace(dottedPath) == "" {
		return nil
	}
	out := cloneMap(overrides)
	parts := strings.Split(dottedPath, ".")
	deleteNested(out, parts)
	if len(out) == 0 {
		return nil
	}
	return out
}

// MarshalOverrides encodes overrides as clean 2-space YAML, returning "" when empty.
func MarshalOverrides(overrides map[string]any) (string, error) {
	if len(overrides) == 0 {
		return "", nil
	}
	return yamlutil.MarshalDocument(overrides)
}

func buildHostListOverride(entry Entry, host string) []any {
	if !entry.HostListObjectShape {
		return []any{host}
	}
	tpl := cloneMap(entry.HostTemplate)
	if len(tpl) == 0 {
		tpl = map[string]any{
			"paths": []any{
				map[string]any{
					"path":     "/",
					"pathType": "Prefix",
				},
			},
		}
	}
	tpl["host"] = host
	return []any{tpl}
}

func formatHostListValue(val any) string {
	slice, ok := val.([]any)
	if !ok || len(slice) == 0 {
		return ""
	}
	switch first := slice[0].(type) {
	case string:
		return first
	case map[string]any:
		if h, ok := first["host"].(string); ok {
			return h
		}
	}
	return fmt.Sprint(slice[0])
}

func getNested(m map[string]any, dottedPath string) (any, bool) {
	if len(m) == 0 {
		return nil, false
	}
	parts := strings.Split(dottedPath, ".")
	var cur any = m
	for _, p := range parts {
		cm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := cm[p]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func setNested(m map[string]any, dottedPath string, value any) {
	parts := strings.Split(dottedPath, ".")
	cur := m
	for i := 0; i < len(parts)-1; i++ {
		p := parts[i]
		next, ok := cur[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[p] = next
		}
		cur = next
	}
	cur[parts[len(parts)-1]] = value
}

func deleteNested(m map[string]any, parts []string) {
	if len(parts) == 0 || m == nil {
		return
	}
	if len(parts) == 1 {
		delete(m, parts[0])
		return
	}
	child, ok := m[parts[0]].(map[string]any)
	if !ok {
		return
	}
	deleteNested(child, parts[1:])
	if len(child) == 0 {
		delete(m, parts[0])
	}
}

func cloneMap(src map[string]any) map[string]any {
	if src == nil {
		return map[string]any{}
	}
	return ir.DeepMergeMaps(nil, src)
}

func valuesEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	switch av := a.(type) {
	case int:
		if bi, ok := asInt(b); ok {
			return av == bi
		}
	case int64:
		if bi, ok := asInt(b); ok {
			return av == int64(bi)
		}
	case float64:
		if bf, ok := asFloat(b); ok {
			return av == bf
		}
	case map[string]any:
		bm, ok := b.(map[string]any)
		if !ok || len(av) != len(bm) {
			return false
		}
		return maps.EqualFunc(av, bm, valuesEqual)
	}
	return reflect.DeepEqual(a, b)
}

func asInt(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case int64:
		return int(t), true
	case float64:
		if t == float64(int(t)) {
			return int(t), true
		}
	}
	return 0, false
}

func asFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	}
	return 0, false
}
