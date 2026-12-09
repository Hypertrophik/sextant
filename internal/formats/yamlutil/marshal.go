package yamlutil

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// MarshalDocument encodes a Kubernetes/GitOps struct into clean 2-space-indented YAML.
func MarshalDocument(doc any) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", fmt.Errorf("encode yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return "", fmt.Errorf("close yaml encoder: %w", err)
	}
	return buf.String(), nil
}

// IsSemverRange reports whether version looks like a SemVer constraint rather than an exact tag.
func IsSemverRange(version string) bool {
	if version == "" {
		return false
	}
	return strings.ContainsAny(version, "*xX><=~^ |")
}

// ParseDurationSeconds parses a Go duration string (e.g. "5m", "90s") into whole seconds.
func ParseDurationSeconds(d string) (int, error) {
	trimmed := strings.TrimSpace(d)
	if trimmed == "" {
		return 0, nil
	}
	parsed, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: %w", d, err)
	}
	if parsed < 0 {
		return 0, fmt.Errorf("duration %q cannot be negative", d)
	}
	return int(math.Round(parsed.Seconds())), nil
}

type namespaceDoc struct {
	APIVersion string       `yaml:"apiVersion"`
	Kind       string       `yaml:"kind"`
	Metadata   namespaceMD  `yaml:"metadata"`
}

type namespaceMD struct {
	Name string `yaml:"name"`
}

type kustomizationDoc struct {
	APIVersion string   `yaml:"apiVersion"`
	Kind       string   `yaml:"kind"`
	Resources  []string `yaml:"resources"`
}

// BuildNamespaceYAML emits a minimal Kubernetes Namespace manifest.
func BuildNamespaceYAML(name string) (string, error) {
	return MarshalDocument(namespaceDoc{
		APIVersion: "v1",
		Kind:       "Namespace",
		Metadata:   namespaceMD{Name: name},
	})
}

// BuildKustomizationYAML emits a Kustomization listing the provided resource filenames.
func BuildKustomizationYAML(resources []string) (string, error) {
	return MarshalDocument(kustomizationDoc{
		APIVersion: "kustomize.config.k8s.io/v1beta1",
		Kind:       "Kustomization",
		Resources:  resources,
	})
}
