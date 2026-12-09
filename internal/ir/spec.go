package ir

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Format identifies a supported GitOps target format.
type Format string

const (
	FormatFlux        Format = "flux"
	FormatArgo        Format = "argocd"
	FormatFleetBundle Format = "fleet"
	FormatFleetHelmOp Format = "fleet-helmop"
)

// WorkloadKind identifies what kind of deployment artifacts a DeploymentSpec manages.
type WorkloadKind string

const (
	WorkloadHelm      WorkloadKind = "helm"
	WorkloadKustomize WorkloadKind = "kustomize"
	WorkloadRawYAML   WorkloadKind = "yaml"
)

// ParseWorkloadKind normalizes user-facing workload names into a canonical WorkloadKind.
func ParseWorkloadKind(raw string) (WorkloadKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "helm":
		return WorkloadHelm, nil
	case "kustomize", "kust":
		return WorkloadKustomize, nil
	case "yaml", "raw", "raw-yaml", "directory":
		return WorkloadRawYAML, nil
	default:
		return "", fmt.Errorf("unsupported workload kind %q (expected: helm, kustomize, yaml)", raw)
	}
}

// KustomizeImage represents a Kustomize image transformer override.
type KustomizeImage struct {
	Name    string `json:"name" yaml:"name"`
	NewName string `json:"newName,omitempty" yaml:"newName,omitempty"`
	NewTag  string `json:"newTag,omitempty" yaml:"newTag,omitempty"`
	Digest  string `json:"digest,omitempty" yaml:"digest,omitempty"`
}

// FormatArgoImage renders a KustomizeImage into Argo CD's "[old=]new[:tag|@digest]" string format.
func FormatArgoImage(img KustomizeImage) string {
	base := strings.TrimSpace(img.Name)
	newName := strings.TrimSpace(img.NewName)
	if newName != "" {
		if base != "" && newName != base {
			base = base + "=" + newName
		} else if base == "" {
			base = newName
		}
	}
	if base == "" {
		return ""
	}
	if digest := strings.TrimSpace(img.Digest); digest != "" {
		return base + "@" + digest
	}
	if tag := strings.TrimSpace(img.NewTag); tag != "" {
		return base + ":" + tag
	}
	return base
}

// ParseArgoImage parses Argo CD's "[old=]new[:tag|@digest]" image override string,
// preserving registry port colons before the final path slash.
func ParseArgoImage(raw string) KustomizeImage {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return KustomizeImage{}
	}
	oldName, target, hasEq := strings.Cut(trimmed, "=")
	if !hasEq {
		target = trimmed
	}

	var base, newTag, digest string
	if atIdx := strings.IndexByte(target, '@'); atIdx >= 0 {
		base = target[:atIdx]
		digest = target[atIdx+1:]
	} else {
		lastSlash := strings.LastIndexByte(target, '/')
		tail := target[lastSlash+1:]
		if colonRel := strings.IndexByte(tail, ':'); colonRel >= 0 {
			colonIdx := lastSlash + 1 + colonRel
			base = target[:colonIdx]
			newTag = target[colonIdx+1:]
		} else {
			base = target
		}
	}

	img := KustomizeImage{
		NewTag: strings.TrimSpace(newTag),
		Digest: strings.TrimSpace(digest),
	}
	if hasEq {
		img.Name = strings.TrimSpace(oldName)
		img.NewName = strings.TrimSpace(base)
	} else {
		img.Name = strings.TrimSpace(base)
	}
	return img
}

// KustomizeOptions captures portable Kustomize overlay settings supported by Flux Kustomization and Argo CD.
type KustomizeOptions struct {
	NamePrefix        string            `json:"namePrefix,omitempty" yaml:"namePrefix,omitempty"`
	NameSuffix        string            `json:"nameSuffix,omitempty" yaml:"nameSuffix,omitempty"`
	CommonLabels      map[string]string `json:"commonLabels,omitempty" yaml:"commonLabels,omitempty"`
	CommonAnnotations map[string]string `json:"commonAnnotations,omitempty" yaml:"commonAnnotations,omitempty"`
	Components        []string          `json:"components,omitempty" yaml:"components,omitempty"`
	Images            []KustomizeImage  `json:"images,omitempty" yaml:"images,omitempty"`
}

// IsEmpty reports whether no Kustomize overrides are populated.
func (k *KustomizeOptions) IsEmpty() bool {
	if k == nil {
		return true
	}
	return k.NamePrefix == "" &&
		k.NameSuffix == "" &&
		len(k.CommonLabels) == 0 &&
		len(k.CommonAnnotations) == 0 &&
		len(k.Components) == 0 &&
		len(k.Images) == 0
}

// RawYAMLOptions captures plain YAML directory traversal and overlay settings.
type RawYAMLOptions struct {
	Recurse  bool     `json:"recurse,omitempty" yaml:"recurse,omitempty"`
	Include  string   `json:"include,omitempty" yaml:"include,omitempty"`
	Exclude  string   `json:"exclude,omitempty" yaml:"exclude,omitempty"`
	Overlays []string `json:"overlays,omitempty" yaml:"overlays,omitempty"`
}

// IsEmpty reports whether no raw-YAML options are populated.
func (r *RawYAMLOptions) IsEmpty() bool {
	if r == nil {
		return true
	}
	return !r.Recurse && r.Include == "" && r.Exclude == "" && len(r.Overlays) == 0
}

// SourceKind identifies how a Helm chart is sourced.
type SourceKind string

const (
	SourceHelmRepo SourceKind = "helm"
	SourceOCI      SourceKind = "oci"
	SourceGit      SourceKind = "git"
	SourceLocal    SourceKind = "local"
)

// ChartSource holds normalized Helm chart coordinates independent of GitOps tool conventions.
type ChartSource struct {
	Kind            SourceKind `json:"kind" yaml:"kind"`
	RepoURL         string     `json:"repoUrl,omitempty" yaml:"repoUrl,omitempty"`
	Registry        string     `json:"registry,omitempty" yaml:"registry,omitempty"`
	RepositoryPath  string     `json:"repositoryPath,omitempty" yaml:"repositoryPath,omitempty"`
	Chart           string     `json:"chart,omitempty" yaml:"chart,omitempty"`
	Version         string     `json:"version,omitempty" yaml:"version,omitempty"`
	GitRef          string     `json:"gitRef,omitempty" yaml:"gitRef,omitempty"`
	GitPath         string     `json:"gitPath,omitempty" yaml:"gitPath,omitempty"`
	LocalPath       string     `json:"localPath,omitempty" yaml:"localPath,omitempty"`
	AuthSecretRef   string     `json:"authSecretRef,omitempty" yaml:"authSecretRef,omitempty"`
	InsecureSkipTLS bool       `json:"insecureSkipTLS,omitempty" yaml:"insecureSkipTLS,omitempty"`
}

// ParseOCIReference parses an oci:// registry reference into registry, repository path, and chart name.
// Example: oci://ghcr.io/stefanprodan/charts/podinfo -> ("ghcr.io", "stefanprodan/charts", "podinfo", nil).
func ParseOCIReference(raw string) (registry, repoPath, chart string, err error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "oci://") {
		return "", "", "", fmt.Errorf("OCI reference %q must begin with oci://", raw)
	}
	trimmed = strings.TrimPrefix(trimmed, "oci://")
	trimmed = strings.TrimRight(trimmed, "/")
	if trimmed == "" {
		return "", "", "", fmt.Errorf("OCI reference %q is empty after oci://", raw)
	}

	parts := strings.Split(trimmed, "/")
	if len(parts) < 2 {
		return "", "", "", fmt.Errorf("OCI reference %q must include registry and chart name", raw)
	}
	for _, p := range parts {
		if p == "" {
			return "", "", "", fmt.Errorf("OCI reference %q contains empty path segment", raw)
		}
	}

	chart = parts[len(parts)-1]
	if strings.ContainsAny(chart, ":@") {
		return "", "", "", fmt.Errorf("OCI reference %q should not include a tag or digest in the chart path; specify version separately", raw)
	}

	registry = parts[0]
	if len(parts) > 2 {
		repoPath = strings.Join(parts[1:len(parts)-1], "/")
	}
	return registry, repoPath, chart, nil
}

// FullOCIURL returns oci://<registry>/<repositoryPath>/<chart> (or oci://<registry>/<chart>).
func (s ChartSource) FullOCIURL() string {
	base := s.OCIRepoBase()
	if base == "" {
		return ""
	}
	if s.Chart == "" {
		return "oci://" + base
	}
	return "oci://" + base + "/" + s.Chart
}

// OCIRepoBase returns <registry>/<repositoryPath> (or <registry>) without the oci:// scheme,
// matching Argo CD's repoURL convention for OCI Helm charts.
func (s ChartSource) OCIRepoBase() string {
	if s.Registry == "" {
		return ""
	}
	if s.RepositoryPath == "" {
		return s.Registry
	}
	return s.Registry + "/" + strings.Trim(s.RepositoryPath, "/")
}

// FluxHelmOCIRepoURL returns oci://<registry>/<repositoryPath> (or oci://<registry>) for legacy
// Flux HelmRepository (type: oci) sources.
func (s ChartSource) FluxHelmOCIRepoURL() string {
	base := s.OCIRepoBase()
	if base == "" {
		return ""
	}
	return "oci://" + base
}

// ValuesFromRef references external Kubernetes ConfigMap or Secret keys injected as Helm values.
type ValuesFromRef struct {
	Kind       string `json:"kind" yaml:"kind"` // ConfigMap or Secret
	Name       string `json:"name" yaml:"name"`
	Namespace  string `json:"namespace,omitempty" yaml:"namespace,omitempty"`
	ValuesKey  string `json:"valuesKey,omitempty" yaml:"valuesKey,omitempty"`
	TargetPath string `json:"targetPath,omitempty" yaml:"targetPath,omitempty"`
	Optional   bool   `json:"optional,omitempty" yaml:"optional,omitempty"`
}

// CRDPolicy describes how Helm CRDs should be managed during install/upgrade.
type CRDPolicy string

const (
	CRDPolicyDefault       CRDPolicy = ""
	CRDPolicyCreate        CRDPolicy = "Create"
	CRDPolicyCreateReplace CRDPolicy = "CreateReplace"
	CRDPolicySkip          CRDPolicy = "Skip"
)

// SyncPolicy models reconciliation timing, drift correction, and Helm lifecycle behavior.
type SyncPolicy struct {
	Interval             string    `json:"interval,omitempty" yaml:"interval,omitempty"`
	Timeout              string    `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	CreateNamespace      bool      `json:"createNamespace,omitempty" yaml:"createNamespace,omitempty"`
	Automated            bool      `json:"automated,omitempty" yaml:"automated,omitempty"`
	Prune                bool      `json:"prune,omitempty" yaml:"prune,omitempty"`
	SelfHeal             bool      `json:"selfHeal,omitempty" yaml:"selfHeal,omitempty"`
	ServerSideApply      bool      `json:"serverSideApply,omitempty" yaml:"serverSideApply,omitempty"`
	CRDPolicy            CRDPolicy `json:"crdPolicy,omitempty" yaml:"crdPolicy,omitempty"`
	Atomic               bool      `json:"atomic,omitempty" yaml:"atomic,omitempty"`
	Force                bool      `json:"force,omitempty" yaml:"force,omitempty"`
	Wait                 *bool     `json:"wait,omitempty" yaml:"wait,omitempty"`
	DisableHooks         bool      `json:"disableHooks,omitempty" yaml:"disableHooks,omitempty"`
	SkipSchemaValidation bool      `json:"skipSchemaValidation,omitempty" yaml:"skipSchemaValidation,omitempty"`
	Retries              int       `json:"retries,omitempty" yaml:"retries,omitempty"`
}

// MinimalSyncPolicy returns conservative defaults for basic Helm chart deployments.
func MinimalSyncPolicy() SyncPolicy {
	return SyncPolicy{
		Interval:        "10m",
		Timeout:         "5m",
		CreateNamespace: true,
		Automated:       true,
	}
}

// ProductionSyncPolicy returns opinionated GitOps defaults with drift correction, pruning, and SSA.
func ProductionSyncPolicy() SyncPolicy {
	return SyncPolicy{
		Interval:        "10m",
		Timeout:         "5m",
		CreateNamespace: true,
		Automated:       true,
		Prune:           true,
		SelfHeal:        true,
		ServerSideApply: true,
		CRDPolicy:       CRDPolicyCreateReplace,
		Retries:         3,
	}
}

// TargetOverride represents a cluster-specific override (Fleet targetCustomizations / Argo ApplicationSet).
type TargetOverride struct {
	Name            string            `json:"name,omitempty" yaml:"name,omitempty"`
	MatchAll        bool              `json:"matchAll,omitempty" yaml:"matchAll,omitempty"`
	ClusterName     string            `json:"clusterName,omitempty" yaml:"clusterName,omitempty"`
	ClusterGroup    string            `json:"clusterGroup,omitempty" yaml:"clusterGroup,omitempty"`
	ClusterSelector map[string]string `json:"clusterSelector,omitempty" yaml:"clusterSelector,omitempty"`
	Namespace       string            `json:"namespace,omitempty" yaml:"namespace,omitempty"`
	Values          map[string]any    `json:"values,omitempty" yaml:"values,omitempty"`
	// DoNotDeploy marks a Fleet targetCustomization that excludes the matched clusters (fleet.yaml only).
	DoNotDeploy bool `json:"doNotDeploy,omitempty" yaml:"doNotDeploy,omitempty"`
}

// ParseFleetTarget parses concise CLI/TUI target selector expressions:
// "" / "none", "all", "cluster:<name>", "group:<name>", or "label:k=v,k2=v2".
func ParseFleetTarget(expr string) ([]TargetOverride, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" || strings.EqualFold(trimmed, "none") {
		return nil, nil
	}
	if strings.EqualFold(trimmed, "all") {
		return []TargetOverride{{Name: "all-clusters", MatchAll: true}}, nil
	}
	if rest, ok := strings.CutPrefix(trimmed, "cluster:"); ok {
		name := strings.TrimSpace(rest)
		if name == "" {
			return nil, fmt.Errorf("empty cluster name in %q", expr)
		}
		return []TargetOverride{{Name: name, ClusterName: name}}, nil
	}
	if rest, ok := strings.CutPrefix(trimmed, "group:"); ok {
		group := strings.TrimSpace(rest)
		if group == "" {
			return nil, fmt.Errorf("empty group name in %q", expr)
		}
		return []TargetOverride{{Name: group, ClusterGroup: group}}, nil
	}
	if rest, ok := strings.CutPrefix(trimmed, "label:"); ok {
		labels := map[string]string{}
		for _, pair := range strings.Split(rest, ",") {
			pair = strings.TrimSpace(pair)
			if pair == "" {
				continue
			}
			k, v, found := strings.Cut(pair, "=")
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if !found || k == "" {
				return nil, fmt.Errorf("invalid label selector %q (expected label:k=v)", expr)
			}
			labels[k] = v
		}
		if len(labels) == 0 {
			return nil, fmt.Errorf("empty label selector in %q", expr)
		}
		return []TargetOverride{{Name: "selector", ClusterSelector: labels}}, nil
	}
	return nil, fmt.Errorf("unsupported fleet target %q (expected: all, none, cluster:<name>, group:<name>, or label:k=v)", expr)
}

// Dependency references an upstream deployment that should become ready first.
type Dependency struct {
	Name      string `json:"name" yaml:"name"`
	Namespace string `json:"namespace,omitempty" yaml:"namespace,omitempty"`
}

// IgnoreRule specifies fields or paths ignored during GitOps drift/diff comparison.
type IgnoreRule struct {
	Group                 string   `json:"group,omitempty" yaml:"group,omitempty"`
	Version               string   `json:"version,omitempty" yaml:"version,omitempty"`
	Kind                  string   `json:"kind" yaml:"kind"`
	Name                  string   `json:"name,omitempty" yaml:"name,omitempty"`
	Namespace             string   `json:"namespace,omitempty" yaml:"namespace,omitempty"`
	JSONPointers          []string `json:"jsonPointers,omitempty" yaml:"jsonPointers,omitempty"`
	JQPathExpressions     []string `json:"jqPathExpressions,omitempty" yaml:"jqPathExpressions,omitempty"`
	ManagedFieldsManagers []string `json:"managedFieldsManagers,omitempty" yaml:"managedFieldsManagers,omitempty"`
}

// DeploymentSpec is the canonical Intermediate Representation (IR) shared by all parsers and renderers.
type DeploymentSpec struct {
	Name                   string            `json:"name" yaml:"name"`
	ReleaseName            string            `json:"releaseName,omitempty" yaml:"releaseName,omitempty"`
	WorkloadKind           WorkloadKind      `json:"workloadKind,omitempty" yaml:"workloadKind,omitempty"`
	TargetNamespace        string            `json:"targetNamespace,omitempty" yaml:"targetNamespace,omitempty"`
	ControllerNamespace    string            `json:"controllerNamespace,omitempty" yaml:"controllerNamespace,omitempty"`
	Labels                 map[string]string `json:"labels,omitempty" yaml:"labels,omitempty"`
	Annotations            map[string]string `json:"annotations,omitempty" yaml:"annotations,omitempty"`
	Source                 ChartSource       `json:"source" yaml:"source"`
	Kustomize              *KustomizeOptions `json:"kustomize,omitempty" yaml:"kustomize,omitempty"`
	RawYAML                *RawYAMLOptions   `json:"rawYaml,omitempty" yaml:"rawYaml,omitempty"`
	Values                 map[string]any    `json:"values,omitempty" yaml:"values,omitempty"`
	ValuesYAML             string            `json:"valuesYaml,omitempty" yaml:"valuesYaml,omitempty"`
	ValuesFiles            []string          `json:"valuesFiles,omitempty" yaml:"valuesFiles,omitempty"`
	ValuesFrom             []ValuesFromRef   `json:"valuesFrom,omitempty" yaml:"valuesFrom,omitempty"`
	Sync                   SyncPolicy        `json:"sync" yaml:"sync"`
	DestinationServer      string            `json:"destinationServer,omitempty" yaml:"destinationServer,omitempty"`
	DestinationClusterName string            `json:"destinationClusterName,omitempty" yaml:"destinationClusterName,omitempty"`
	Targets                []TargetOverride  `json:"targets,omitempty" yaml:"targets,omitempty"`
	DependsOn              []Dependency      `json:"dependsOn,omitempty" yaml:"dependsOn,omitempty"`
	IgnoreDifferences      []IgnoreRule      `json:"ignoreDifferences,omitempty" yaml:"ignoreDifferences,omitempty"`
	SourceFormat           Format            `json:"sourceFormat,omitempty" yaml:"sourceFormat,omitempty"`
	Unmapped               map[string]any    `json:"unmapped,omitempty" yaml:"unmapped,omitempty"`
}

// EffectiveWorkloadKind returns WorkloadKind, defaulting empty strings to WorkloadHelm.
func (d *DeploymentSpec) EffectiveWorkloadKind() WorkloadKind {
	if d == nil || d.WorkloadKind == "" {
		return WorkloadHelm
	}
	return d.WorkloadKind
}

// EffectiveReleaseName returns ReleaseName when set, falling back to Name.
func (d *DeploymentSpec) EffectiveReleaseName() string {
	if d.ReleaseName != "" {
		return d.ReleaseName
	}
	return d.Name
}

// EffectiveValues combines ValuesYAML (parsed as YAML map) with structured Values overlaid on top.
func (d *DeploymentSpec) EffectiveValues() (map[string]any, error) {
	merged := map[string]any{}
	if strings.TrimSpace(d.ValuesYAML) != "" {
		var parsed map[string]any
		if err := yaml.Unmarshal([]byte(d.ValuesYAML), &parsed); err != nil {
			return nil, fmt.Errorf("parse valuesYaml: %w", err)
		}
		if parsed != nil {
			merged = DeepMergeMaps(merged, parsed)
		}
	}
	if len(d.Values) > 0 {
		merged = DeepMergeMaps(merged, d.Values)
	}
	if len(merged) == 0 {
		return nil, nil
	}
	return merged, nil
}

// Validate checks required IR fields before rendering target manifests.
func (d *DeploymentSpec) Validate() error {
	if d == nil {
		return fmt.Errorf("deployment spec is nil")
	}
	if strings.TrimSpace(d.Name) == "" {
		return fmt.Errorf("deployment name is required")
	}
	switch d.Source.Kind {
	case SourceHelmRepo:
		if d.EffectiveWorkloadKind() != WorkloadHelm {
			return fmt.Errorf("helm repository source is only supported for helm workloads")
		}
		if strings.TrimSpace(d.Source.RepoURL) == "" {
			return fmt.Errorf("helm repository URL is required for helm source")
		}
		if strings.TrimSpace(d.Source.Chart) == "" {
			return fmt.Errorf("chart name is required for helm source")
		}
	case SourceOCI:
		if strings.TrimSpace(d.Source.Registry) == "" {
			return fmt.Errorf("OCI registry is required for oci source")
		}
		if strings.TrimSpace(d.Source.Chart) == "" {
			return fmt.Errorf("chart name is required for oci source")
		}
	case SourceGit:
		if strings.TrimSpace(d.Source.RepoURL) == "" {
			return fmt.Errorf("git repository URL is required for git source")
		}
		if strings.TrimSpace(d.Source.GitPath) == "" {
			return fmt.Errorf("git chart path is required for git source")
		}
	case SourceLocal:
		if strings.TrimSpace(d.Source.LocalPath) == "" {
			return fmt.Errorf("local path is required for local source")
		}
	default:
		return fmt.Errorf("unsupported source kind %q", d.Source.Kind)
	}
	return nil
}

// ToDNS1123 converts an arbitrary string into a valid Kubernetes DNS-1123 label (<= 63 chars).
func ToDNS1123(input string) string {
	lower := strings.ToLower(strings.TrimSpace(input))
	var b strings.Builder
	prevDash := false
	for _, r := range lower {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlnum {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	res := strings.Trim(b.String(), "-")
	if len(res) > 63 {
		res = strings.TrimRight(res[:63], "-")
	}
	if res == "" {
		return "app"
	}
	return res
}

// DeepMergeMaps returns a fresh deep-merged map where src keys override dst keys.
func DeepMergeMaps(dst, src map[string]any) map[string]any {
	out := make(map[string]any, len(dst)+len(src))
	maps.Copy(out, dst)
	for k, v := range src {
		if srcMap, ok := v.(map[string]any); ok {
			if dstMap, ok := out[k].(map[string]any); ok {
				out[k] = DeepMergeMaps(dstMap, srcMap)
				continue
			}
			out[k] = DeepMergeMaps(nil, srcMap)
			continue
		}
		out[k] = v
	}
	return out
}

// SetNestedValue sets a dotted key path (e.g. "service.port=8080") on a map, parsing scalar types.
func SetNestedValue(m map[string]any, dottedPath, rawValue string) {
	if m == nil || strings.TrimSpace(dottedPath) == "" {
		return
	}
	parts := strings.Split(dottedPath, ".")
	cur := m
	for i := 0; i < len(parts)-1; i++ {
		part := strings.TrimSpace(parts[i])
		if part == "" {
			continue
		}
		next, ok := cur[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[part] = next
		}
		cur = next
	}
	last := strings.TrimSpace(parts[len(parts)-1])
	if last != "" {
		cur[last] = parseScalarValue(rawValue)
	}
}

func parseScalarValue(raw string) any {
	switch raw {
	case "true":
		return true
	case "false":
		return false
	case "null":
		return nil
	}
	if i, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return i
	}
	if f, err := strconv.ParseFloat(raw, 64); err == nil {
		return f
	}
	return raw
}
