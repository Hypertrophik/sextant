package cli_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"sextant/internal/cli"
)

func TestCLIFormats(t *testing.T) {
	cmd := cli.NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"formats"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("formats failed: %v", err)
	}
	for _, expected := range []string{"flux", "argocd", "fleet", "fleet-helmop"} {
		if !strings.Contains(out.String(), expected) {
			t.Fatalf("formats output missing %q:\n%s", expected, out.String())
		}
	}
}

func TestCLIGenerateAndValidateAllFormats(t *testing.T) {
	tmp := t.TempDir()
	valuesFile := filepath.Join(tmp, "values.yaml")
	if err := os.WriteFile(valuesFile, []byte("replicaCount: 2\nservice:\n  port: 9898\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args []string
	}{
		{
			name: "flux",
			args: []string{
				"generate", "--to", "flux",
				"--chart", "oci://ghcr.io/stefanprodan/charts/podinfo",
				"--version", "6.17.0",
				"-n", "podinfo",
				"-f", valuesFile,
				"--set", "ui.message=hello",
				"--include-kustomization",
				"-o", filepath.Join(tmp, "flux"),
			},
		},
		{
			name: "argocd",
			args: []string{
				"generate", "--to", "argocd",
				"--chart", "oci://ghcr.io/stefanprodan/charts/podinfo",
				"--version", "6.17.0",
				"-n", "podinfo",
				"-f", valuesFile,
				"-o", filepath.Join(tmp, "argocd"),
			},
		},
		{
			name: "fleet",
			args: []string{
				"generate", "--to", "fleet",
				"--repo", "https://kubernetes.github.io/ingress-nginx",
				"--chart", "ingress-nginx",
				"--version", "4.12.0",
				"-n", "ingress-nginx",
				"--fleet-gitrepo",
				"--fleet-gitrepo-url", "https://github.com/org/bundles",
				"-o", filepath.Join(tmp, "fleet"),
			},
		},
		{
			name: "fleet-helmop",
			args: []string{
				"generate", "--to", "fleet-helmop",
				"--chart", "oci://ghcr.io/stefanprodan/charts/podinfo",
				"--version", "6.17.0",
				"-n", "podinfo",
				"-o", filepath.Join(tmp, "fleet-helmop"),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := cli.NewRootCmd()
			var out, errBuf bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errBuf)
			cmd.SetArgs(tc.args)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("generate %s failed: %v\nstderr: %s", tc.name, err, errBuf.String())
			}

			valCmd := cli.NewRootCmd()
			var valOut, valErr bytes.Buffer
			valCmd.SetOut(&valOut)
			valCmd.SetErr(&valErr)
			valCmd.SetArgs([]string{"validate", filepath.Join(tmp, tc.name)})
			if err := valCmd.Execute(); err != nil {
				t.Fatalf("validate %s failed: %v\nout: %s\nerr: %s", tc.name, err, valOut.String(), valErr.String())
			}
		})
	}
}

func TestCLIRefusesOverwriteWithoutFlag(t *testing.T) {
	tmp := t.TempDir()
	args := []string{
		"generate", "--to", "argocd",
		"--chart", "oci://ghcr.io/stefanprodan/charts/podinfo",
		"--version", "6.17.0",
		"-n", "podinfo",
		"-o", tmp,
	}

	cmd1 := cli.NewRootCmd()
	cmd1.SetArgs(args)
	if err := cmd1.Execute(); err != nil {
		t.Fatalf("initial generate failed: %v", err)
	}

	cmd2 := cli.NewRootCmd()
	cmd2.SetArgs(args)
	if err := cmd2.Execute(); err == nil {
		t.Fatalf("expected error on overwrite without --overwrite")
	}

	cmd3 := cli.NewRootCmd()
	cmd3.SetArgs(append(args, "--overwrite"))
	if err := cmd3.Execute(); err != nil {
		t.Fatalf("expected overwrite with --overwrite to succeed: %v", err)
	}
}

func TestCLIInspectLocalAndValuesSchemaValidation(t *testing.T) {
	tmp := t.TempDir()
	chartDir := filepath.Join(tmp, "demo")
	if err := os.MkdirAll(chartDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte("apiVersion: v2\nname: demo\nversion: 1.0.0\nappVersion: 2.1.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "values.yaml"), []byte("replicas: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	schemaPath := filepath.Join(chartDir, "values.schema.json")
	if err := os.WriteFile(schemaPath, []byte(`{"type":"object","properties":{"replicas":{"type":"integer","minimum":1}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	inspectCmd := cli.NewRootCmd()
	var inspectOut bytes.Buffer
	inspectCmd.SetOut(&inspectOut)
	inspectCmd.SetArgs([]string{"inspect", chartDir})
	if err := inspectCmd.Execute(); err != nil {
		t.Fatalf("inspect local dir failed: %v", err)
	}
	if !strings.Contains(inspectOut.String(), "Name:            demo") || !strings.Contains(inspectOut.String(), "Values Schema:   true") {
		t.Fatalf("unexpected inspect output:\n%s", inspectOut.String())
	}

	okCmd := cli.NewRootCmd()
	var okOut, okErr bytes.Buffer
	okCmd.SetOut(&okOut)
	okCmd.SetErr(&okErr)
	okCmd.SetArgs([]string{
		"generate", "--to", "flux",
		"--chart", "oci://ghcr.io/example/charts/demo",
		"--version", "1.0.0",
		"--set", "replicas=2",
		"--values-schema", schemaPath,
		"--validate-values",
	})
	if err := okCmd.Execute(); err != nil {
		t.Fatalf("generate with valid --values-schema failed: %v\nerr: %s", err, okErr.String())
	}

	badCmd := cli.NewRootCmd()
	var badOut, badErr bytes.Buffer
	badCmd.SetOut(&badOut)
	badCmd.SetErr(&badErr)
	badCmd.SetArgs([]string{
		"generate", "--to", "flux",
		"--chart", "oci://ghcr.io/example/charts/demo",
		"--version", "1.0.0",
		"--set", "replicas=0",
		"--values-schema", schemaPath,
		"--validate-values",
	})
	if err := badCmd.Execute(); err == nil {
		t.Fatalf("expected generate to fail when replicas=0 violates values.schema.json")
	}
}

func TestCLIConvertCrossFormatAndValidate(t *testing.T) {
	tmp := t.TempDir()
	fluxDir := filepath.Join(tmp, "flux")
	argoDir := filepath.Join(tmp, "argo")
	fleetDir := filepath.Join(tmp, "fleet")
	helmOpDir := filepath.Join(tmp, "helmop")
	fluxRoundtripDir := filepath.Join(tmp, "flux-rt")

	run := func(args ...string) {
		t.Helper()
		cmd := cli.NewRootCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("command %v failed: %v\nstdout:\n%s\nstderr:\n%s", args, err, outBuf.String(), errBuf.String())
		}
	}

	run("generate", "--to", "flux",
		"--chart", "oci://ghcr.io/stefanprodan/charts/podinfo",
		"--version", "6.17.0",
		"-n", "podinfo",
		"--set", "replicaCount=3",
		"-o", fluxDir,
	)
	run("convert", "--from", fluxDir, "--to", "argocd", "-o", argoDir)
	run("convert", "--from", argoDir, "--to", "fleet", "-o", fleetDir)
	run("convert", "--from", fleetDir, "--to", "fleet-helmop", "--fleet-target", "all", "-o", helmOpDir)
	run("convert", "--from", helmOpDir, "--to", "flux", "-o", fluxRoundtripDir)
	run("validate", argoDir, fleetDir, helmOpDir, fluxRoundtripDir)

	rtBytes, err := os.ReadFile(filepath.Join(fluxRoundtripDir, "helmrelease.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rtBytes), "replicaCount: 3") {
		t.Fatalf("expected replicaCount: 3 to survive 4-hop cycle:\n%s", string(rtBytes))
	}
}

func TestCLINonHelmGenerateConvertAndValidate(t *testing.T) {
	tmp := t.TempDir()
	fluxKustDir := filepath.Join(tmp, "flux-kust")
	fluxRawDir := filepath.Join(tmp, "flux-raw")
	argoKustDir := filepath.Join(tmp, "argo-kust")
	fleetKustDir := filepath.Join(tmp, "fleet-kust")
	fluxRTD := filepath.Join(tmp, "flux-rt")
	bareFleetDir := filepath.Join(tmp, "bare-fleet")
	argoFromBareDir := filepath.Join(tmp, "argo-from-bare")

	run := func(args ...string) {
		t.Helper()
		cmd := cli.NewRootCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("command %v failed: %v\nstdout:\n%s\nstderr:\n%s", args, err, outBuf.String(), errBuf.String())
		}
	}

	run("generate", "--to", "flux",
		"--workload", "kustomize",
		"--git-repo", "https://github.com/org/apps",
		"--git-path", "overlays/prod",
		"--kustomize-name-prefix", "prod-",
		"--kustomize-image", "ghcr.io/org/app:v2.0.0",
		"-n", "prod",
		"-o", fluxKustDir,
	)
	run("generate", "--to", "flux",
		"--workload", "yaml",
		"--git-repo", "https://github.com/org/infra",
		"--git-path", "manifests",
		"--yaml-recurse",
		"-n", "infra",
		"-o", fluxRawDir,
	)
	run("convert", "--from", fluxKustDir, "--to", "argocd", "-o", argoKustDir)
	run("convert", "--from", argoKustDir, "--to", "fleet", "--fleet-gitrepo", "-o", fleetKustDir)
	run("convert", "--from", fleetKustDir, "--to", "flux", "-o", fluxRTD)
	run("validate", fluxKustDir, fluxRawDir, argoKustDir, fleetKustDir, fluxRTD)

	argoAppBytes, err := os.ReadFile(filepath.Join(argoKustDir, "application.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(argoAppBytes), "namePrefix: prod-") ||
		!strings.Contains(string(argoAppBytes), "ghcr.io/org/app:v2.0.0") {
		t.Fatalf("expected Kustomize overrides preserved in Argo CD Application:\n%s", string(argoAppBytes))
	}

	if err := os.MkdirAll(bareFleetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bareFleetDir, "fleet.yaml"), []byte("name: web\ndefaultNamespace: web\nkustomize:\n  dir: overlays/staging\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("convert", "--from", bareFleetDir, "--git-repo", "https://github.com/org/apps", "--git-ref", "main", "--to", "argocd", "-o", argoFromBareDir)
	run("validate", argoFromBareDir)
}

func TestCLITemplateLocalAndFromManifest(t *testing.T) {
	tmp := t.TempDir()
	fleetDir := filepath.Join(tmp, "fleet-local")
	chartDir := filepath.Join(fleetDir, "demo")
	if err := os.MkdirAll(filepath.Join(chartDir, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(chartDir, "crds"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte("apiVersion: v2\nname: demo\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "values.yaml"), []byte("replicas: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "templates", "deploy.yaml"), []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: {{ .Release.Name }}\n  namespace: {{ .Release.Namespace }}\nspec:\n  replicas: {{ .Values.replicas }}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "templates", "NOTES.txt"), []byte("Deployed {{ .Release.Name }}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "crds", "crd.yaml"), []byte("apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: demos.example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := cli.NewRootCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{
		"template",
		"--local", chartDir,
		"--name", "demo-rel",
		"-n", "apps",
		"--set", "replicas=3",
		"--include-crds",
		"--show-notes",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("template --local failed: %v\nstderr: %s", err, errBuf.String())
	}
	out := outBuf.String()
	if !strings.Contains(out, "replicas: 3") || !strings.Contains(out, "demos.example.com") {
		t.Fatalf("expected rendered Deployment and CRD in template stdout:\n%s", out)
	}
	if !strings.Contains(errBuf.String(), "Deployed demo-rel") {
		t.Fatalf("expected NOTES.txt in stderr, got:\n%s", errBuf.String())
	}

	fleetFile := filepath.Join(fleetDir, "fleet.yaml")
	if err := os.WriteFile(fleetFile, []byte("name: demo\ndefaultNamespace: apps\nhelm:\n  releaseName: demo-from\n  chart: ./demo\n  values:\n    replicas: 4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fromCmd := cli.NewRootCmd()
	var fromOut, fromErr bytes.Buffer
	fromCmd.SetOut(&fromOut)
	fromCmd.SetErr(&fromErr)
	fromCmd.SetArgs([]string{"template", "--from", fleetFile})
	if err := fromCmd.Execute(); err != nil {
		t.Fatalf("template --from failed: %v\nstderr: %s", err, fromErr.String())
	}
	if !strings.Contains(fromOut.String(), "replicas: 4") || !strings.Contains(fromOut.String(), "name: demo-from") {
		t.Fatalf("expected template --from output to render replicas: 4, got:\n%s", fromOut.String())
	}
}

func TestCLITemplateFromRejectsLocalChartOutsideInputDir(t *testing.T) {
	tmp := t.TempDir()
	for _, chartRef := range []string{filepath.Join(tmp, "elsewhere"), "../elsewhere"} {
		fleetDir := filepath.Join(tmp, "bundle")
		if err := os.MkdirAll(fleetDir, 0o755); err != nil {
			t.Fatal(err)
		}
		fleetFile := filepath.Join(fleetDir, "fleet.yaml")
		if err := os.WriteFile(fleetFile, []byte("name: demo\nhelm:\n  chart: "+chartRef+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := cli.NewRootCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"template", "--from", fleetFile})
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "stay inside") {
			t.Fatalf("expected chart path %q to be rejected, got err=%v", chartRef, err)
		}
	}
}

func TestCLITemplateFromIgnoresManifestInsecureFlag(t *testing.T) {
	var plainRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainRequests.Add(1)
		http.NotFound(w, r)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	tmp := t.TempDir()
	manifest := "apiVersion: fleet.cattle.io/v1alpha1\nkind: HelmOp\nmetadata:\n  name: demo\nspec:\n  insecureSkipTLSVerify: true\n  helm:\n    repo: oci://" + host + "/charts\n    chart: demo\n    version: 1.0.0\n"
	manifestPath := filepath.Join(tmp, "helmop.yaml")
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := cli.NewRootCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"template", "--from", manifestPath})
	if err := cmd.Execute(); err == nil {
		t.Fatalf("expected TLS fetch against a plain-HTTP registry to fail")
	}
	if n := plainRequests.Load(); n != 0 {
		t.Fatalf("manifest insecureSkipTLSVerify downgraded the fetch to plain HTTP (%d requests)", n)
	}
	if !strings.Contains(errBuf.String(), "fetching over TLS anyway") {
		t.Fatalf("expected insecure-manifest note on stderr, got:\n%s", errBuf.String())
	}
}

func TestCLIConvertStripsTerminalEscapesFromDiagnostics(t *testing.T) {
	tmp := t.TempDir()
	manifest := "apiVersion: \"helm.toolkit.fluxcd.io/v2beta2\\e]0;pwned\\a\\e[2J\"\nkind: HelmRelease\nmetadata:\n  name: demo\nspec:\n  chart:\n    spec:\n      chart: demo\n      sourceRef:\n        kind: HelmRepository\n        name: demo\n---\napiVersion: source.toolkit.fluxcd.io/v1\nkind: HelmRepository\nmetadata:\n  name: demo\nspec:\n  url: https://charts.example.com\n"
	manifestPath := filepath.Join(tmp, "hr.yaml")
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := cli.NewRootCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"convert", "--from", manifestPath, "--to", "argocd"})
	_ = cmd.Execute()
	if !strings.Contains(errBuf.String(), "FLUX_API_VERSION_UPGRADED") {
		t.Fatalf("expected apiVersion diagnostic on stderr, got:\n%s", errBuf.String())
	}
	if strings.ContainsAny(errBuf.String(), "\x1b\x07") {
		t.Fatalf("stderr contains raw terminal control characters: %q", errBuf.String())
	}
}

func TestCLIArchInitTreeLintAndGeneratePlacement(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "platform-repo")

	run := func(args ...string) (string, string, error) {
		t.Helper()
		cmd := cli.NewRootCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return outBuf.String(), errBuf.String(), err
	}

	// 1. Scaffold multi-environment Flux repo
	if _, errOut, err := run("arch", "init", "--to", "flux", "--topology", "environments", "--name", "acme-prod", "-o", repoDir); err != nil {
		t.Fatalf("arch init failed: %v\nstderr: %s", err, errOut)
	}

	// 2. Validate scaffolded repo with sextant validate
	if out, errOut, err := run("validate", repoDir); err != nil {
		t.Fatalf("validate scaffolded repo failed: %v\nout: %s\nerr: %s", err, out, errOut)
	}

	// 3. Place a workload into the apps tier (base) via sextant generate --tier
	if _, errOut, err := run(
		"generate", "--to", "flux",
		"--chart", "oci://ghcr.io/stefanprodan/charts/podinfo",
		"--version", "6.17.0",
		"-n", "podinfo",
		"--tier", "apps",
		"-o", repoDir,
	); err != nil {
		t.Fatalf("generate --tier failed: %v\nstderr: %s", err, errOut)
	}

	// 4. Verify placed files and parent kustomization registration
	if _, err := os.Stat(filepath.Join(repoDir, "apps", "base", "podinfo", "helmrelease.yaml")); err != nil {
		t.Fatalf("expected placed helmrelease.yaml in apps/base/podinfo: %v", err)
	}
	baseKust, err := os.ReadFile(filepath.Join(repoDir, "apps", "base", "kustomization.yaml"))
	if err != nil || !strings.Contains(string(baseKust), "podinfo") {
		t.Fatalf("expected podinfo registered in apps/base/kustomization.yaml, got err=%v:\n%s", err, string(baseKust))
	}

	// 5. Inspect tree & strict lint
	treeOut, _, err := run("arch", "tree", repoDir)
	if err != nil {
		t.Fatalf("arch tree failed: %v", err)
	}
	if !strings.Contains(treeOut, "Blueprint: acme-prod") || !strings.Contains(treeOut, "podinfo") || !strings.Contains(treeOut, "No layout issues detected") {
		t.Fatalf("unexpected arch tree output:\n%s", treeOut)
	}
	lintOut, _, err := run("arch", "lint", "--strict", repoDir)
	if err != nil || !strings.Contains(lintOut, "No layout issues detected") {
		t.Fatalf("expected clean arch lint --strict, got err=%v out=%s", err, lintOut)
	}

	// 6. Introduce an orphan workload dir and confirm lint --strict catches it and exits non-zero
	orphanDir := filepath.Join(repoDir, "apps", "base", "orphan-app")
	if err := os.MkdirAll(orphanDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "helmrelease.yaml"), []byte("apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata:\n  name: orphan-app\nspec:\n  interval: 10m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lintOut, _, err = run("arch", "lint", "--strict", repoDir)
	if err == nil || !strings.Contains(lintOut, "ORPHAN_WORKLOAD_DIR") {
		t.Fatalf("expected strict lint to fail with ORPHAN_WORKLOAD_DIR, got err=%v out:\n%s", err, lintOut)
	}
}

func TestGenerateTierReportsInvalidBlueprintInsteadOfNotFound(t *testing.T) {
	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, ".sextant.yaml"), []byte("version: v1\nformat: flux\ntopology: bogus\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := cli.NewRootCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{
		"generate", "--to", "flux",
		"--chart", "oci://ghcr.io/stefanprodan/charts/podinfo",
		"--version", "6.17.0",
		"--tier", "apps",
		"-o", repoDir,
	})
	err := cmd.Execute()
	if err == nil || strings.Contains(err.Error(), "no .sextant.yaml blueprint found") || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("expected the blueprint validation error, got: %v", err)
	}
}

func TestArchInitArgoMatrixStrategyAndNotices(t *testing.T) {
	run := func(args ...string) (string, error) {
		cmd := cli.NewRootCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return errBuf.String(), err
	}

	rolling := filepath.Join(t.TempDir(), "rolling")
	stderr, err := run("arch", "init", "--to", "argocd", "--topology", "fleet-matrix", "-o", rolling)
	if err != nil {
		t.Fatalf("arch init failed: %v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, "ARGO_PROGRESSIVE_SYNCS_REQUIRED") {
		t.Fatalf("expected progressive syncs notice on stderr, got:\n%s", stderr)
	}

	perTier := filepath.Join(t.TempDir(), "per-tier")
	if stderr, err := run("arch", "init", "--to", "argocd", "--topology", "fleet-matrix", "--argo-matrix-strategy", "per-tier", "-o", perTier); err != nil {
		t.Fatalf("arch init per-tier failed: %v\n%s", err, stderr)
	}
	bp, err := os.ReadFile(filepath.Join(perTier, ".sextant.yaml"))
	if err != nil || !strings.Contains(string(bp), "argoMatrixStrategy: per-tier") {
		t.Fatalf("expected per-tier strategy in blueprint, got err=%v:\n%s", err, bp)
	}

	flux := filepath.Join(t.TempDir(), "flux")
	if stderr, err := run("arch", "init", "--to", "flux", "--topology", "fleet-matrix", "-o", flux); err != nil {
		t.Fatalf("flux arch init failed: %v\n%s", err, stderr)
	}
	if raw, _ := os.ReadFile(filepath.Join(flux, ".sextant.yaml")); strings.Contains(string(raw), "argoMatrixStrategy") {
		t.Fatalf("non-Argo blueprint must not record argoMatrixStrategy:\n%s", raw)
	}

	if _, err := run("arch", "init", "--to", "argocd", "--topology", "fleet-matrix", "--argo-matrix-strategy", "waves"); err == nil {
		t.Fatalf("expected invalid --argo-matrix-strategy to fail")
	}
}

func TestArchTreeMaxFilesFlag(t *testing.T) {
	tmp := t.TempDir()
	for i := range 5 {
		path := filepath.Join(tmp, "manifests", fmt.Sprintf("cm%d.yaml", i))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(fmt.Sprintf("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm%d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cmd := cli.NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"arch", "tree", tmp, "--max-files", "3"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "exceeds maximum 3 YAML files") || !strings.Contains(err.Error(), "--max-files") {
		t.Fatalf("expected max-files error with flag hint, got %v", err)
	}

	ok := cli.NewRootCmd()
	ok.SetOut(&out)
	ok.SetArgs([]string{"arch", "lint", tmp, "--max-files", "10"})
	if err := ok.Execute(); err != nil {
		t.Fatalf("arch lint under limit: %v", err)
	}
}
