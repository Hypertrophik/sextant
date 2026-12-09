package formats

import (
	"fmt"
	"strings"

	"sextant/internal/ir"
)

// Adapter translates bidirectionally between a specific GitOps format and the canonical DeploymentSpec IR.
type Adapter interface {
	Format() ir.Format
	DisplayName() string
	Description() string
	Render(spec *ir.DeploymentSpec, opts ir.RenderOptions) (*ir.RenderResult, error)
	Detect(files []ir.InputFile) bool
	Parse(files []ir.InputFile) (*ir.ParseResult, error)
}

// Registry stores all registered GitOps format adapters in display order.
type Registry struct {
	order    []ir.Format
	adapters map[ir.Format]Adapter
}

// NewRegistry initializes an empty format registry.
func NewRegistry() *Registry {
	return &Registry{
		adapters: make(map[ir.Format]Adapter),
	}
}

// Register adds or replaces a format adapter.
func (r *Registry) Register(a Adapter) {
	f := a.Format()
	if _, exists := r.adapters[f]; !exists {
		r.order = append(r.order, f)
	}
	r.adapters[f] = a
}

// Get looks up a format adapter by canonical ir.Format.
func (r *Registry) Get(f ir.Format) (Adapter, error) {
	a, ok := r.adapters[f]
	if !ok {
		return nil, fmt.Errorf("unknown format %q", f)
	}
	return a, nil
}

// List returns all registered adapters in registration order.
func (r *Registry) List() []Adapter {
	out := make([]Adapter, 0, len(r.order))
	for _, f := range r.order {
		out = append(out, r.adapters[f])
	}
	return out
}

// Detect returns all registered formats that match the provided YAML input files.
func (r *Registry) Detect(files []ir.InputFile) []ir.Format {
	var matched []ir.Format
	for _, a := range r.List() {
		if a.Detect(files) {
			matched = append(matched, a.Format())
		}
	}
	return matched
}

// ParseAuto detects (or honors forcedFormat) and parses input GitOps manifests into canonical IR specs.
func (r *Registry) ParseAuto(files []ir.InputFile, forcedFormat ir.Format) (*ir.ParseResult, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("no YAML files provided")
	}
	if forcedFormat != "" {
		adapter, err := r.Get(forcedFormat)
		if err != nil {
			return nil, err
		}
		return adapter.Parse(files)
	}

	detected := r.Detect(files)
	if len(detected) == 0 {
		return nil, fmt.Errorf("could not auto-detect a supported GitOps format (expected Flux HelmRelease/Kustomization, Argo CD Application/ApplicationSet, Fleet fleet.yaml/GitRepo, or Fleet HelmOp)")
	}
	if len(detected) > 1 {
		names := make([]string, len(detected))
		for i, f := range detected {
			names[i] = string(f)
		}
		return nil, fmt.Errorf("ambiguous input directory matched multiple formats (%s); specify --from-format explicitly", strings.Join(names, ", "))
	}

	adapter, err := r.Get(detected[0])
	if err != nil {
		return nil, err
	}
	return adapter.Parse(files)
}

// ParseFormat normalizes user-facing format names and aliases into a canonical ir.Format.
func ParseFormat(name string) (ir.Format, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "flux", "fluxcd", "flux-v2", "flux2":
		return ir.FormatFlux, nil
	case "argo", "argocd", "argo-cd":
		return ir.FormatArgo, nil
	case "fleet", "fleet-yaml", "fleet-bundle", "rancher-fleet":
		return ir.FormatFleetBundle, nil
	case "fleet-helmop", "helmop", "fleet-helmops", "helmops":
		return ir.FormatFleetHelmOp, nil
	default:
		return "", fmt.Errorf("unsupported format %q (expected: flux, argocd, fleet, fleet-helmop)", name)
	}
}
