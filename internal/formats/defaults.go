package formats

import (
	"sextant/internal/formats/argo"
	"sextant/internal/formats/fleet"
	"sextant/internal/formats/flux"
)

// NewDefaultRegistry returns a Registry populated with all built-in GitOps format adapters.
func NewDefaultRegistry() *Registry {
	reg := NewRegistry()
	reg.Register(flux.New())
	reg.Register(argo.New())
	reg.Register(fleet.NewBundleAdapter())
	reg.Register(fleet.NewHelmOpAdapter())
	return reg
}
