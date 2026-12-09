package values_test

import (
	"strings"
	"testing"

	"sextant/internal/values"
)

func TestInspectAndMinimalDiffPodinfoStyle(t *testing.T) {
	defaultYAML := `
# Number of replicas to run
replicaCount: 1
image:
  repository: ghcr.io/stefanprodan/podinfo
  tag: 6.17.0
  pullPolicy: IfNotPresent
service:
  type: ClusterIP
  externalPort: 9898
ingress:
  enabled: false
  className: ""
  hosts:
    - host: podinfo.local
      paths:
        - path: /
          pathType: ImplementationSpecific
ui:
  # UI banner message
  message: ""
`
	schema := `{
		"type": "object",
		"properties": {
			"replicaCount": {"type": "integer", "description": "Schema replica count"},
			"service": {"type": "object", "properties": {"type": {"type": "string", "enum": ["ClusterIP", "NodePort", "LoadBalancer"]}}}
		}
	}`

	cat := values.Inspect(defaultYAML, schema)
	if len(cat.Common) < 5 {
		t.Fatalf("expected at least 5 common knobs, got %d (%+v)", len(cat.Common), cat.Common)
	}
	if cat.Common[0].Path != "replicaCount" || cat.Common[0].Description != "Schema replica count" {
		t.Fatalf("unexpected first common knob: %+v", cat.Common[0])
	}

	var overrides map[string]any
	var replicaEntry, ingressEnabled, ingressHosts values.Entry
	for _, e := range cat.Common {
		switch e.Path {
		case "replicaCount":
			replicaEntry = e
		case "ingress.enabled":
			ingressEnabled = e
		case "ingress.hosts":
			ingressHosts = e
		}
	}

	var err error
	overrides, err = values.ApplyOverride(overrides, replicaEntry, "3")
	if err != nil {
		t.Fatal(err)
	}
	overrides, err = values.ApplyOverride(overrides, ingressEnabled, "true")
	if err != nil {
		t.Fatal(err)
	}
	overrides, err = values.ApplyOverride(overrides, ingressHosts, "app.example.com")
	if err != nil {
		t.Fatal(err)
	}

	yamlOut, err := values.MarshalOverrides(overrides)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(yamlOut, "replicaCount: 3") ||
		!strings.Contains(yamlOut, "host: app.example.com") ||
		!strings.Contains(yamlOut, "pathType: ImplementationSpecific") {
		t.Fatalf("expected structured ingress host paths preserved in diff:\n%s", yamlOut)
	}

	// Resetting back to default prunes the field and empty parent map.
	overrides, err = values.ApplyOverride(overrides, replicaEntry, "1")
	if err != nil {
		t.Fatal(err)
	}
	if _, overridden := values.CurrentValue(overrides, replicaEntry); overridden {
		t.Fatalf("expected replicaCount to no longer be overridden after reset to default")
	}

	// Search should locate non-common scalar keys with YAML comment descriptions.
	hits := cat.Search("ui.message")
	if len(hits) != 1 || hits[0].Description != "UI banner message" {
		t.Fatalf("unexpected search hits for ui.message: %+v", hits)
	}
}

func TestInspectStringListHostsAndPrefixedComponent(t *testing.T) {
	defaultYAML := `
controller:
  replicaCount: 2
  service:
    type: LoadBalancer
ingress:
  enabled: false
  hosts:
    - chart-example.local
persistence:
  enabled: false
  size: 10Gi
  storageClassName: ""
`
	cat := values.Inspect(defaultYAML, "")
	var hostsEntry, ctrlReplica values.Entry
	for _, e := range cat.Common {
		switch e.Path {
		case "ingress.hosts":
			hostsEntry = e
		case "controller.replicaCount":
			ctrlReplica = e
		}
	}
	if !ctrlReplica.IsCommon || ctrlReplica.DefaultText != "2" {
		t.Fatalf("expected prefixed controller.replicaCount as common knob, got %+v", ctrlReplica)
	}
	if hostsEntry.HostListObjectShape || hostsEntry.DefaultText != "chart-example.local" {
		t.Fatalf("expected string-slice host list, got %+v", hostsEntry)
	}

	overrides, err := values.ApplyOverride(nil, hostsEntry, "grafana.internal")
	if err != nil {
		t.Fatal(err)
	}
	cur, ok := values.CurrentValue(overrides, hostsEntry)
	if !ok || cur != "grafana.internal" {
		t.Fatalf("expected grafana.internal override, got ok=%v cur=%q", ok, cur)
	}
}
