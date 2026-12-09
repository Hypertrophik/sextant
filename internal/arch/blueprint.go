package arch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"sextant/internal/ir"
)

const (
	// BlueprintFileName is the repository layout descriptor written at the root of an architected GitOps repo.
	BlueprintFileName = ".sextant.yaml"
	// BlueprintVersion is the current .sextant.yaml schema version.
	BlueprintVersion = "v1"

	maxBlueprintBytes = 1 << 20
)

// TopologyKind selects the structural layout pattern for a GitOps repository.
type TopologyKind string

const (
	TopologySingleTiered TopologyKind = "single-tiered"
	TopologyEnvironments TopologyKind = "environments"
	TopologyFleetMatrix  TopologyKind = "fleet-matrix"
)

// ParseTopology normalizes user-facing topology names into a canonical TopologyKind.
func ParseTopology(raw string) (TopologyKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "single-tiered", "single":
		return TopologySingleTiered, nil
	case "environments", "overlays", "env":
		return TopologyEnvironments, nil
	case "fleet-matrix", "matrix":
		return TopologyFleetMatrix, nil
	default:
		return "", fmt.Errorf("unsupported topology %q (expected: single-tiered, environments, fleet-matrix)", raw)
	}
}

// ArgoMatrixStrategy selects how the Argo CD fleet-matrix topology sequences tiers.
type ArgoMatrixStrategy string

const (
	// ArgoMatrixRollingSync generates one ApplicationSet (environment x tier) whose Progressive Sync
	// RollingSync steps enforce tier order. Requires progressive syncs enabled on the ApplicationSet controller.
	ArgoMatrixRollingSync ArgoMatrixStrategy = "rolling-sync"
	// ArgoMatrixPerTier generates one ApplicationSet per tier. ApplicationSets ignore sync waves, so tier order is
	// not enforced; kept for clusters that cannot enable progressive syncs.
	ArgoMatrixPerTier ArgoMatrixStrategy = "per-tier"
)

// ParseArgoMatrixStrategy normalizes a user-facing Argo CD fleet-matrix strategy name.
func ParseArgoMatrixStrategy(raw string) (ArgoMatrixStrategy, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "rolling-sync", "rollingsync", "rolling":
		return ArgoMatrixRollingSync, nil
	case "per-tier", "pertier":
		return ArgoMatrixPerTier, nil
	default:
		return "", fmt.Errorf("unsupported Argo CD matrix strategy %q (expected: rolling-sync, per-tier)", raw)
	}
}

// TierSpec models an ordered reconciliation layer (e.g. crds -> infrastructure -> apps).
type TierSpec struct {
	Name        string   `yaml:"name" json:"name"`
	Order       int      `yaml:"order" json:"order"`
	DependsOn   []string `yaml:"dependsOn,omitempty" json:"dependsOn,omitempty"`
	Wait        bool     `yaml:"wait,omitempty" json:"wait,omitempty"`
	Description string   `yaml:"description,omitempty" json:"description,omitempty"`
}

// EnvironmentSpec models a cluster or environment overlay target inside a repository blueprint.
type EnvironmentSpec struct {
	Name    string            `yaml:"name" json:"name"`
	Cluster string            `yaml:"cluster,omitempty" json:"cluster,omitempty"`
	Labels  map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
}

// Blueprint describes an architected GitOps repository stored in .sextant.yaml.
type Blueprint struct {
	Version             string             `yaml:"version" json:"version"`
	Name                string             `yaml:"name,omitempty" json:"name,omitempty"`
	Format              ir.Format          `yaml:"format" json:"format"`
	Topology            TopologyKind       `yaml:"topology" json:"topology"`
	GitRepoURL          string             `yaml:"gitRepoUrl,omitempty" json:"gitRepoUrl,omitempty"`
	GitBranch           string             `yaml:"gitBranch,omitempty" json:"gitBranch,omitempty"`
	ControllerNamespace string             `yaml:"controllerNamespace,omitempty" json:"controllerNamespace,omitempty"`
	FluxGitSourceName   string             `yaml:"fluxGitSourceName,omitempty" json:"fluxGitSourceName,omitempty"`
	ArgoProject         string             `yaml:"argoProject,omitempty" json:"argoProject,omitempty"`
	ArgoMatrixStrategy  ArgoMatrixStrategy `yaml:"argoMatrixStrategy,omitempty" json:"argoMatrixStrategy,omitempty"`
	Tiers               []TierSpec         `yaml:"tiers" json:"tiers"`
	Environments        []EnvironmentSpec  `yaml:"environments,omitempty" json:"environments,omitempty"`
}

// DefaultTiers returns the standard three-layer GitOps bootstrap chain: crds -> infrastructure -> apps.
func DefaultTiers() []TierSpec {
	return []TierSpec{
		{
			Name:        "crds",
			Order:       0,
			Wait:        true,
			Description: "CustomResourceDefinitions and cluster prerequisites",
		},
		{
			Name:        "infrastructure",
			Order:       1,
			DependsOn:   []string{"crds"},
			Wait:        true,
			Description: "Controllers, ingress, cert-manager, secrets, and observability",
		},
		{
			Name:        "apps",
			Order:       2,
			DependsOn:   []string{"infrastructure"},
			Wait:        false,
			Description: "Application and tenant workloads",
		},
	}
}

// DefaultEnvironments returns default cluster/environment targets for the given topology.
func DefaultEnvironments(topology TopologyKind) []EnvironmentSpec {
	if topology == TopologySingleTiered {
		return []EnvironmentSpec{
			{Name: "main"},
		}
	}
	return []EnvironmentSpec{
		{Name: "dev", Labels: map[string]string{"env": "dev"}},
		{Name: "staging", Labels: map[string]string{"env": "staging"}},
		{Name: "prod", Labels: map[string]string{"env": "prod"}},
	}
}

// ParseTiersCSV parses a comma-separated tier chain (e.g. "crds,infrastructure,apps") into ordered TierSpecs.
func ParseTiersCSV(raw string) ([]TierSpec, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("tiers list cannot be empty")
	}
	parts := strings.Split(raw, ",")
	tiers := make([]TierSpec, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for i, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			return nil, fmt.Errorf("empty tier name at position %d", i+1)
		}
		name := ir.ToDNS1123(trimmed)
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("duplicate tier name %q", name)
		}
		seen[name] = struct{}{}
		var deps []string
		if i > 0 {
			deps = []string{tiers[i-1].Name}
		}
		tiers = append(tiers, TierSpec{
			Name:      name,
			Order:     i,
			DependsOn: deps,
			Wait:      i < len(parts)-1,
		})
	}
	return tiers, nil
}

// ParseEnvironmentsCSV parses a comma-separated environment list (e.g. "dev,staging,prod").
func ParseEnvironmentsCSV(raw string) ([]EnvironmentSpec, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("environments list cannot be empty")
	}
	parts := strings.Split(raw, ",")
	envs := make([]EnvironmentSpec, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for i, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			return nil, fmt.Errorf("empty environment name at position %d", i+1)
		}
		name := ir.ToDNS1123(trimmed)
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("duplicate environment name %q", name)
		}
		seen[name] = struct{}{}
		envs = append(envs, EnvironmentSpec{
			Name:   name,
			Labels: map[string]string{"env": name},
		})
	}
	return envs, nil
}

// ApplyDefaults populates unset Blueprint fields with standard GitOps defaults.
func (b *Blueprint) ApplyDefaults() {
	if b == nil {
		return
	}
	if strings.TrimSpace(b.Version) == "" {
		b.Version = BlueprintVersion
	}
	if strings.TrimSpace(b.Name) == "" {
		b.Name = "gitops-cluster"
	} else {
		b.Name = ir.ToDNS1123(b.Name)
	}
	if b.Format == "" {
		b.Format = ir.FormatFlux
	}
	if b.Topology == "" {
		b.Topology = TopologyEnvironments
	}
	if strings.TrimSpace(b.GitRepoURL) == "" {
		b.GitRepoURL = "https://github.com/example/gitops-repo.git"
	}
	if strings.TrimSpace(b.GitBranch) == "" {
		b.GitBranch = "main"
	}
	if strings.TrimSpace(b.FluxGitSourceName) == "" {
		b.FluxGitSourceName = "flux-system"
	}
	if strings.TrimSpace(b.ArgoProject) == "" {
		b.ArgoProject = "default"
	}
	if b.Format == ir.FormatArgo && b.Topology == TopologyFleetMatrix && b.ArgoMatrixStrategy == "" {
		b.ArgoMatrixStrategy = ArgoMatrixRollingSync
	}
	if len(b.Tiers) == 0 {
		b.Tiers = DefaultTiers()
	}
	b.Tiers = normalizeTierOrder(b.Tiers)
	if len(b.Environments) == 0 {
		b.Environments = DefaultEnvironments(b.Topology)
	}
}

// normalizeTierOrder returns a sorted copy of tiers (never mutating the caller's slice). When every tier shares
// the same Order (typically a hand-written blueprint that omits `order`), Order is derived from dependency depth
// so engines that sequence by Order (Argo CD sync waves, RollingSync steps) agree with engines that use dependsOn.
func normalizeTierOrder(tiers []TierSpec) []TierSpec {
	out := slices.Clone(tiers)
	if len(out) > 1 && allSameOrder(out) {
		byName := make(map[string]int, len(out))
		for i, t := range out {
			byName[t.Name] = i
		}
		depth := make(map[string]int, len(out))
		visiting := map[string]bool{}
		var depthOf func(name string) int
		depthOf = func(name string) int {
			if d, ok := depth[name]; ok {
				return d
			}
			idx, ok := byName[name]
			if !ok || visiting[name] {
				return 0 // unknown tier or cycle: Validate reports it
			}
			visiting[name] = true
			d := 0
			for _, dep := range out[idx].DependsOn {
				if dep != name {
					d = max(d, depthOf(dep)+1)
				}
			}
			visiting[name] = false
			depth[name] = d
			return d
		}
		for i := range out {
			out[i].Order = depthOf(out[i].Name)
		}
	}
	slices.SortStableFunc(out, func(a, b TierSpec) int { return a.Order - b.Order })
	return out
}

func allSameOrder(tiers []TierSpec) bool {
	for _, t := range tiers[1:] {
		if t.Order != tiers[0].Order {
			return false
		}
	}
	return true
}

// Validate checks that format, topology, tiers, dependency DAG, and environments are well-formed.
func (b *Blueprint) Validate() error {
	if b == nil {
		return fmt.Errorf("blueprint is nil")
	}
	switch b.Format {
	case ir.FormatFlux, ir.FormatArgo, ir.FormatFleetBundle, ir.FormatFleetHelmOp:
	default:
		return fmt.Errorf("unsupported blueprint format %q", b.Format)
	}
	switch b.Topology {
	case TopologySingleTiered, TopologyEnvironments, TopologyFleetMatrix:
	default:
		return fmt.Errorf("unsupported blueprint topology %q", b.Topology)
	}
	switch b.ArgoMatrixStrategy {
	case "", ArgoMatrixRollingSync, ArgoMatrixPerTier:
	default:
		return fmt.Errorf("unsupported argoMatrixStrategy %q (expected: rolling-sync, per-tier)", b.ArgoMatrixStrategy)
	}
	if len(b.Tiers) == 0 {
		return fmt.Errorf("blueprint must define at least one tier")
	}

	tierByName := make(map[string]TierSpec, len(b.Tiers))
	for _, t := range b.Tiers {
		if strings.TrimSpace(t.Name) == "" || ir.ToDNS1123(t.Name) != t.Name {
			return fmt.Errorf("invalid tier name %q (must be lowercase DNS-1123)", t.Name)
		}
		if _, dup := tierByName[t.Name]; dup {
			return fmt.Errorf("duplicate tier %q", t.Name)
		}
		tierByName[t.Name] = t
	}

	for _, t := range b.Tiers {
		for _, dep := range t.DependsOn {
			if dep == t.Name {
				return fmt.Errorf("tier %q cannot depend on itself", t.Name)
			}
			if _, ok := tierByName[dep]; !ok {
				return fmt.Errorf("tier %q depends on unknown tier %q", t.Name, dep)
			}
		}
	}

	// Detect cycles in tier dependencies via 3-color DFS.
	state := make(map[string]int, len(b.Tiers))
	var visit func(name string) error
	visit = func(name string) error {
		switch state[name] {
		case 1:
			return fmt.Errorf("dependency cycle detected involving tier %q", name)
		case 2:
			return nil
		}
		state[name] = 1
		for _, dep := range tierByName[name].DependsOn {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[name] = 2
		return nil
	}
	for _, t := range b.Tiers {
		if err := visit(t.Name); err != nil {
			return err
		}
	}

	// Order drives Argo CD sync waves and RollingSync steps; dependsOn drives Flux and Fleet. They must agree.
	for _, t := range b.Tiers {
		for _, dep := range t.DependsOn {
			if d := tierByName[dep]; d.Order >= t.Order {
				return fmt.Errorf("tier %q (order %d) depends on %q (order %d); a dependency must have a lower order", t.Name, t.Order, dep, d.Order)
			}
		}
	}

	envSeen := make(map[string]struct{}, len(b.Environments))
	for _, env := range b.Environments {
		if strings.TrimSpace(env.Name) == "" || ir.ToDNS1123(env.Name) != env.Name {
			return fmt.Errorf("invalid environment name %q (must be lowercase DNS-1123)", env.Name)
		}
		if _, dup := envSeen[env.Name]; dup {
			return fmt.Errorf("duplicate environment %q", env.Name)
		}
		envSeen[env.Name] = struct{}{}
	}
	if (b.Topology == TopologyEnvironments || b.Topology == TopologyFleetMatrix) && len(b.Environments) == 0 {
		return fmt.Errorf("topology %q requires at least one environment", b.Topology)
	}
	return nil
}

// FindTier looks up a tier by name (case-insensitive).
func (b *Blueprint) FindTier(name string) (TierSpec, bool) {
	if b == nil {
		return TierSpec{}, false
	}
	target := strings.TrimSpace(name)
	for _, t := range b.Tiers {
		if strings.EqualFold(t.Name, target) {
			return t, true
		}
	}
	return TierSpec{}, false
}

// FindEnvironment looks up an environment by name (case-insensitive).
func (b *Blueprint) FindEnvironment(name string) (EnvironmentSpec, bool) {
	if b == nil {
		return EnvironmentSpec{}, false
	}
	target := strings.TrimSpace(name)
	for _, e := range b.Environments {
		if strings.EqualFold(e.Name, target) {
			return e, true
		}
	}
	return EnvironmentSpec{}, false
}

// EffectiveControllerNamespace returns the controller namespace configured on the blueprint
// or the standard default namespace for the blueprint's GitOps format.
func (b *Blueprint) EffectiveControllerNamespace() string {
	if b != nil && strings.TrimSpace(b.ControllerNamespace) != "" {
		return strings.TrimSpace(b.ControllerNamespace)
	}
	if b == nil {
		return "flux-system"
	}
	switch b.Format {
	case ir.FormatArgo:
		return "argocd"
	case ir.FormatFleetBundle, ir.FormatFleetHelmOp:
		return "fleet-default"
	default:
		return "flux-system"
	}
}

// LoadBlueprint reads and validates <repoRoot>/.sextant.yaml safely via os.OpenRoot,
// rejecting symlinks, non-regular files, and oversized blueprints.
func LoadBlueprint(repoRoot string) (*Blueprint, error) {
	path := filepath.Join(repoRoot, BlueprintFileName)
	root, err := os.OpenRoot(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("open blueprint root %s: %w", repoRoot, err)
	}
	defer root.Close()

	fi, err := root.Lstat(BlueprintFileName)
	if err != nil {
		return nil, fmt.Errorf("read blueprint %s: %w", path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular or symlinked blueprint %s", path)
	}
	if fi.Size() > maxBlueprintBytes {
		return nil, fmt.Errorf("blueprint %s exceeds %d byte limit", path, maxBlueprintBytes)
	}

	raw, err := root.ReadFile(BlueprintFileName)
	if err != nil {
		return nil, fmt.Errorf("read blueprint %s: %w", path, err)
	}
	var bp Blueprint
	if err := yaml.Unmarshal(raw, &bp); err != nil {
		return nil, fmt.Errorf("parse blueprint %s: %w", path, err)
	}
	bp.ApplyDefaults()
	if err := bp.Validate(); err != nil {
		return nil, fmt.Errorf("invalid blueprint %s: %w", path, err)
	}
	return &bp, nil
}

// ErrBlueprintNotFound is returned by LocateBlueprint when no .sextant.yaml exists in the searched directories.
var ErrBlueprintNotFound = errors.New("no " + BlueprintFileName + " blueprint found")

// FindBlueprintUpwards is LocateBlueprint reduced to a found/not-found boolean (invalid blueprints count as not found).
func FindBlueprintUpwards(startDir string) (string, *Blueprint, bool) {
	root, bp, err := LocateBlueprint(startDir)
	return root, bp, err == nil
}

// LocateBlueprint searches startDir and up to 5 parent directories for .sextant.yaml,
// stopping before /, os.TempDir(), or the user's home directory for isolation.
// It returns ErrBlueprintNotFound when none exists, or the load error for the nearest blueprint that is invalid.
func LocateBlueprint(startDir string) (string, *Blueprint, error) {
	trimmed := strings.TrimSpace(startDir)
	if trimmed == "" {
		trimmed = "."
	}
	absDir, err := filepath.Abs(trimmed)
	if err != nil {
		return "", nil, err
	}
	if info, statErr := os.Lstat(absDir); statErr == nil && !info.IsDir() {
		absDir = filepath.Dir(absDir)
	}

	tempDir := filepath.Clean(os.TempDir())
	homeDir, _ := os.UserHomeDir()
	if homeDir != "" {
		homeDir = filepath.Clean(homeDir)
	}

	cur := filepath.Clean(absDir)
	for step := 0; step <= 5; step++ {
		if cur == "" || cur == "/" || cur == tempDir || (homeDir != "" && cur == homeDir) {
			break
		}
		candidate := filepath.Join(cur, BlueprintFileName)
		if _, err := os.Lstat(candidate); err == nil {
			bp, loadErr := LoadBlueprint(cur)
			if loadErr != nil {
				return "", nil, loadErr
			}
			return cur, bp, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "", nil, ErrBlueprintNotFound
}
