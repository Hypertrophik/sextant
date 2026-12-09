package validate_test

import (
	"os"
	"path/filepath"
	"testing"

	"sextant/internal/validate"
)

func TestAllEmbeddedSchemasCompile(t *testing.T) {
	v := validate.Default()
	for _, key := range validate.SchemaKeys() {
		errs := v.ValidateYAML("not: [valid", key)
		if len(errs) == 0 {
			t.Fatalf("expected parse error for schema %q", key)
		}
	}
}

func TestValidateYAMLAcceptsAndRejects(t *testing.T) {
	v := validate.Default()

	validFluxHR := `apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  chartRef:
    kind: OCIRepository
    name: podinfo
  values:
    replicaCount: 2
    nested:
      enabled: true
`
	if errs := v.ValidateYAML(validFluxHR, "flux_helmrelease_v2"); len(errs) > 0 {
		t.Fatalf("expected valid Flux HelmRelease, got %v", errs)
	}

	invalidFluxTypo := `apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: podinfo
spec:
  interval: 10m
  unknownFieldTypo: true
`
	if errs := v.ValidateYAML(invalidFluxTypo, "flux_helmrelease_v2"); len(errs) == 0 {
		t.Fatalf("expected schema error for unknownFieldTypo")
	}

	wrongKind := `apiVersion: helm.toolkit.fluxcd.io/v2
kind: WrongKind
metadata:
  name: podinfo
spec:
  interval: 10m
`
	if errs := v.ValidateYAML(wrongKind, "flux_helmrelease_v2"); len(errs) == 0 {
		t.Fatalf("expected error for wrong kind")
	}

	validFleet := `name: podinfo
defaultNamespace: podinfo
createNamespace: true
helm:
  repo: oci://ghcr.io/stefanprodan/charts/podinfo
  version: 6.17.0
  values:
    replicaCount: 2
`
	if errs := v.ValidateYAML(validFleet, "fleet_fleetyaml"); len(errs) > 0 {
		t.Fatalf("expected valid fleet.yaml, got %v", errs)
	}

	invalidFleet := `name: podinfo
helm:
  timeoutSeconds: "not-an-int"
`
	if errs := v.ValidateYAML(invalidFleet, "fleet_fleetyaml"); len(errs) == 0 {
		t.Fatalf("expected type error for non-integer timeoutSeconds")
	}
}

func TestValidateMultiDocFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bundle.yaml")
	multi := `apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  url: oci://ghcr.io/stefanprodan/charts/podinfo
  ref:
    tag: 6.17.0
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: podinfo
  namespace: flux-system
spec:
  interval: 10m
  chartRef:
    kind: OCIRepository
    name: podinfo
`
	if err := os.WriteFile(path, []byte(multi), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := validate.Default().ValidateFile(path)
	if err != nil {
		t.Fatalf("ValidateFile() error: %v", err)
	}
	if rep.Documents != 2 || len(rep.Errors) > 0 {
		t.Fatalf("unexpected report: %+v", rep)
	}
}
