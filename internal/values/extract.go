package values

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

const maxCatalogEntries = 1000

// EntryKind classifies the scalar/structured shape of a chart value knob.
type EntryKind string

const (
	KindBool     EntryKind = "bool"
	KindInt      EntryKind = "int"
	KindFloat    EntryKind = "float"
	KindString   EntryKind = "string"
	KindHostList EntryKind = "host-list"
)

// Entry represents one discoverable configuration field inside a chart's values.yaml.
type Entry struct {
	Path                string
	Category            string
	Label               string
	Kind                EntryKind
	Enum                []string
	Default             any
	DefaultText         string
	Description         string
	IsCommon            bool
	Priority            int
	HostListObjectShape bool
	HostTemplate        map[string]any
}

// Catalog holds all parsed default values, prioritized common deploy knobs, and searchable leaves.
type Catalog struct {
	Defaults map[string]any
	Common   []Entry
	All      []Entry
}

type schemaMeta struct {
	description string
	enum        []string
	typ         string
}

type commonRule struct {
	suffix   string
	category string
	label    string
	priority int
	enumHint []string
}

var commonRules = []commonRule{
	{suffix: "replicaCount", category: "Scaling", label: "Replica Count", priority: 10},
	{suffix: "replicas", category: "Scaling", label: "Replicas", priority: 11},
	{suffix: "autoscaling.enabled", category: "Scaling", label: "Autoscaling Enabled", priority: 12},
	{suffix: "autoscaling.minReplicas", category: "Scaling", label: "Autoscaling Min Replicas", priority: 13},
	{suffix: "autoscaling.maxReplicas", category: "Scaling", label: "Autoscaling Max Replicas", priority: 14},

	{suffix: "ingress.enabled", category: "Ingress & Exposure", label: "Ingress Enabled", priority: 20},
	{suffix: "ingress.className", category: "Ingress & Exposure", label: "Ingress Class", priority: 21},
	{suffix: "ingress.ingressClassName", category: "Ingress & Exposure", label: "Ingress Class", priority: 22},
	{suffix: "ingress.hosts", category: "Ingress & Exposure", label: "Ingress Host", priority: 23},
	{suffix: "service.type", category: "Ingress & Exposure", label: "Service Type", priority: 24, enumHint: []string{"ClusterIP", "LoadBalancer", "NodePort", "ExternalName"}},
	{suffix: "service.port", category: "Ingress & Exposure", label: "Service Port", priority: 25},
	{suffix: "service.httpPort", category: "Ingress & Exposure", label: "Service HTTP Port", priority: 26},

	{suffix: "persistence.enabled", category: "Persistence", label: "Persistence Enabled", priority: 30},
	{suffix: "persistence.size", category: "Persistence", label: "Persistence Size", priority: 31},
	{suffix: "persistence.storageClass", category: "Persistence", label: "Storage Class", priority: 32},
	{suffix: "persistence.storageClassName", category: "Persistence", label: "Storage Class", priority: 33},

	{suffix: "resources.requests.cpu", category: "Resources", label: "CPU Request", priority: 40},
	{suffix: "resources.requests.memory", category: "Resources", label: "Memory Request", priority: 41},
	{suffix: "resources.limits.cpu", category: "Resources", label: "CPU Limit", priority: 42},
	{suffix: "resources.limits.memory", category: "Resources", label: "Memory Limit", priority: 43},

	{suffix: "image.repository", category: "Image", label: "Image Repository", priority: 50},
	{suffix: "image.tag", category: "Image", label: "Image Tag", priority: 51},
	{suffix: "image.pullPolicy", category: "Image", label: "Image Pull Policy", priority: 52, enumHint: []string{"IfNotPresent", "Always", "Never"}},
}

// Inspect parses a chart's default values.yaml and optional values.schema.json into a searchable Catalog.
func Inspect(defaultValuesYAML, schemaJSON string) *Catalog {
	cat := &Catalog{
		Defaults: map[string]any{},
	}
	if strings.TrimSpace(defaultValuesYAML) == "" {
		return cat
	}

	var defaults map[string]any
	if err := yaml.Unmarshal([]byte(defaultValuesYAML), &defaults); err == nil && defaults != nil {
		cat.Defaults = defaults
	}

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(defaultValuesYAML), &doc); err != nil || len(doc.Content) == 0 {
		return cat
	}

	schemaInfo := parseSchemaMetadata(schemaJSON)
	var entries []Entry
	walkYAMLNode(doc.Content[0], "", "", schemaInfo, &entries)

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})
	if len(entries) > maxCatalogEntries {
		entries = entries[:maxCatalogEntries]
	}
	cat.All = entries

	var common []Entry
	for _, e := range entries {
		if e.IsCommon {
			common = append(common, e)
		}
	}
	sort.Slice(common, func(i, j int) bool {
		if common[i].Priority != common[j].Priority {
			return common[i].Priority < common[j].Priority
		}
		return common[i].Path < common[j].Path
	})
	cat.Common = common
	return cat
}

// Search filters All entries by case-insensitive substring match across path, label, category, and description.
func (c *Catalog) Search(query string) []Entry {
	if c == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return c.All
	}
	var out []Entry
	for _, e := range c.All {
		if strings.Contains(strings.ToLower(e.Path), q) ||
			strings.Contains(strings.ToLower(e.Label), q) ||
			strings.Contains(strings.ToLower(e.Category), q) ||
			strings.Contains(strings.ToLower(e.Description), q) {
			out = append(out, e)
		}
	}
	return out
}

func walkYAMLNode(node *yaml.Node, prefix, inheritedComment string, schemaInfo map[string]schemaMeta, out *[]Entry) {
	if node == nil || len(*out) >= maxCatalogEntries {
		return
	}
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	if node.Kind != yaml.MappingNode {
		return
	}

	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode := node.Content[i]
		valNode := node.Content[i+1]
		if valNode.Kind == yaml.AliasNode && valNode.Alias != nil {
			valNode = valNode.Alias
		}
		key := strings.TrimSpace(keyNode.Value)
		if key == "" {
			continue
		}
		fullPath := key
		if prefix != "" {
			fullPath = prefix + "." + key
		}

		comment := cleanYAMLComment(keyNode.HeadComment, keyNode.LineComment, valNode.LineComment)
		if comment == "" {
			comment = inheritedComment
		}

		if valNode.Kind == yaml.MappingNode {
			walkYAMLNode(valNode, fullPath, "", schemaInfo, out)
			continue
		}

		if valNode.Kind == yaml.SequenceNode {
			if isIngressHostsPath(fullPath) {
				if entry, ok := buildHostListEntry(fullPath, valNode, comment, schemaInfo); ok {
					*out = append(*out, entry)
				}
			}
			continue
		}

		if valNode.Kind == yaml.ScalarNode {
			entry := buildScalarEntry(fullPath, valNode, comment, schemaInfo)
			*out = append(*out, entry)
		}
	}
}

func buildScalarEntry(path string, valNode *yaml.Node, comment string, schemaInfo map[string]schemaMeta) Entry {
	kind, val, text := decodeScalarNode(valNode)
	entry := Entry{
		Path:        path,
		Category:    "Other",
		Label:       path,
		Kind:        kind,
		Default:     val,
		DefaultText: text,
		Description: comment,
	}

	if sm, ok := schemaInfo[path]; ok {
		if sm.description != "" {
			entry.Description = sm.description
		}
		if len(sm.enum) > 0 {
			entry.Enum = sm.enum
		}
		// Refine type if default is null/empty and schema declares type explicitly.
		if val == nil {
			switch sm.typ {
			case "boolean":
				entry.Kind = KindBool
			case "integer":
				entry.Kind = KindInt
			case "number":
				entry.Kind = KindFloat
			case "string":
				entry.Kind = KindString
			}
		}
	}

	applyCommonClassification(&entry)
	return entry
}

func buildHostListEntry(path string, seqNode *yaml.Node, comment string, schemaInfo map[string]schemaMeta) (Entry, bool) {
	var rawList []any
	if err := seqNode.Decode(&rawList); err != nil {
		return Entry{}, false
	}

	objectShape := false
	defaultHost := ""
	var template map[string]any

	if len(rawList) > 0 {
		switch first := rawList[0].(type) {
		case string:
			defaultHost = first
		case map[string]any:
			objectShape = true
			template = first
			if h, ok := first["host"].(string); ok {
				defaultHost = h
			}
		default:
			return Entry{}, false
		}
	} else {
		// Empty hosts: [] defaults to object shape on standard Helm charts when ingress.hosts is a list.
		objectShape = true
		template = map[string]any{
			"paths": []any{
				map[string]any{
					"path":     "/",
					"pathType": "Prefix",
				},
			},
		}
	}

	entry := Entry{
		Path:                path,
		Category:            "Other",
		Label:               path,
		Kind:                KindHostList,
		Default:             rawList,
		DefaultText:         defaultHost,
		Description:         comment,
		HostListObjectShape: objectShape,
		HostTemplate:        template,
	}
	if sm, ok := schemaInfo[path]; ok && sm.description != "" {
		entry.Description = sm.description
	}
	applyCommonClassification(&entry)
	return entry, true
}

func applyCommonClassification(entry *Entry) {
	depth := strings.Count(entry.Path, ".")
	for _, rule := range commonRules {
		matched := entry.Path == rule.suffix || (strings.HasSuffix(entry.Path, "."+rule.suffix) && depth <= strings.Count(rule.suffix, ".")+1)
		if !matched {
			continue
		}
		entry.IsCommon = true
		entry.Category = rule.category
		entry.Priority = rule.priority
		label := rule.label
		if entry.Path != rule.suffix {
			comp := strings.Split(entry.Path, ".")[0]
			label = comp + " " + label
		}
		entry.Label = label
		if len(entry.Enum) == 0 && len(rule.enumHint) > 0 {
			entry.Enum = rule.enumHint
		}
		return
	}
}

func isIngressHostsPath(path string) bool {
	return path == "ingress.hosts" || strings.HasSuffix(path, ".ingress.hosts") && strings.Count(path, ".") <= 2
}

func decodeScalarNode(node *yaml.Node) (EntryKind, any, string) {
	switch node.Tag {
	case "!!bool":
		b := strings.EqualFold(node.Value, "true")
		return KindBool, b, strconv.FormatBool(b)
	case "!!int":
		if i, err := strconv.ParseInt(node.Value, 10, 64); err == nil {
			return KindInt, int(i), node.Value
		}
		return KindString, node.Value, node.Value
	case "!!float":
		if f, err := strconv.ParseFloat(node.Value, 64); err == nil {
			return KindFloat, f, node.Value
		}
		return KindString, node.Value, node.Value
	case "!!null":
		return KindString, nil, ""
	default:
		return KindString, node.Value, node.Value
	}
}

func cleanYAMLComment(comments ...string) string {
	for _, raw := range comments {
		lines := strings.Split(raw, "\n")
		var kept []string
		for _, line := range lines {
			cleaned := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "#"))
			cleaned = strings.TrimPrefix(cleaned, "-- ")
			cleaned = strings.TrimSpace(cleaned)
			if cleaned == "" || strings.HasPrefix(cleaned, "@schema") || strings.HasPrefix(cleaned, "$schema") {
				continue
			}
			kept = append(kept, cleaned)
		}
		if len(kept) > 0 {
			return strings.Join(kept, " ")
		}
	}
	return ""
}

func parseSchemaMetadata(schemaJSON string) map[string]schemaMeta {
	out := make(map[string]schemaMeta)
	if strings.TrimSpace(schemaJSON) == "" {
		return out
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(schemaJSON), &root); err != nil {
		return out
	}
	walkJSONSchemaProps(root, "", out)
	return out
}

func walkJSONSchemaProps(node map[string]any, prefix string, out map[string]schemaMeta) {
	props, ok := node["properties"].(map[string]any)
	if !ok {
		return
	}
	for k, rawProp := range props {
		propMap, ok := rawProp.(map[string]any)
		if !ok {
			continue
		}
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		meta := schemaMeta{}
		if desc, ok := propMap["description"].(string); ok {
			meta.description = strings.TrimSpace(desc)
		}
		switch t := propMap["type"].(type) {
		case string:
			meta.typ = t
		case []any:
			for _, item := range t {
				if s, ok := item.(string); ok && s != "null" {
					meta.typ = s
					break
				}
			}
		}
		if rawEnum, ok := propMap["enum"].([]any); ok {
			for _, v := range rawEnum {
				if v != nil {
					meta.enum = append(meta.enum, fmt.Sprint(v))
				}
			}
		}
		if meta.description != "" || len(meta.enum) > 0 || meta.typ != "" {
			out[path] = meta
		}
		walkJSONSchemaProps(propMap, path, out)
	}
}
