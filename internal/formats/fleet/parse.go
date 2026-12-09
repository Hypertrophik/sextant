package fleet

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"sextant/internal/formats/yamlutil"
	"sextant/internal/ir"
)

// Detect reports whether input files include a Rancher Fleet fleet.yaml / fleet.yml or GitRepo manifest.
func (a *BundleAdapter) Detect(files []ir.InputFile) bool {
	for _, f := range files {
		base := strings.ToLower(path.Base(filepath.ToSlash(f.Path)))
		if base == "fleet.yaml" || base == "fleet.yml" {
			return true
		}
		docs, err := yamlutil.SplitYAMLDocuments(f.Content)
		if err != nil {
			continue
		}
		for _, doc := range docs {
			if yamlutil.GetString(doc, "apiVersion") == "fleet.cattle.io/v1alpha1" &&
				yamlutil.GetString(doc, "kind") == "GitRepo" {
				return true
			}
		}
	}
	return false
}

// Parse converts a Rancher Fleet fleet.yaml bundle (+ optional sibling values.yaml and GitRepo) or standalone GitRepo into IR.
func (a *BundleAdapter) Parse(files []ir.InputFile) (*ir.ParseResult, error) {
	res := &ir.ParseResult{SourceFormat: ir.FormatFleetBundle}

	fileLookup := make(map[string]ir.InputFile, len(files))
	var fleetFiles []ir.InputFile
	var gitRepos []map[string]any

	for _, f := range files {
		cleanRel := path.Clean(filepath.ToSlash(f.Path))
		fileLookup[cleanRel] = f
		base := strings.ToLower(path.Base(cleanRel))
		if base == "fleet.yaml" || base == "fleet.yml" {
			fleetFiles = append(fleetFiles, f)
			continue
		}
		docs, err := yamlutil.SplitYAMLDocuments(f.Content)
		if err != nil {
			continue
		}
		for _, doc := range docs {
			if yamlutil.GetString(doc, "apiVersion") == "fleet.cattle.io/v1alpha1" &&
				yamlutil.GetString(doc, "kind") == "GitRepo" {
				gitRepos = append(gitRepos, doc)
			}
		}
	}

	if len(fleetFiles) == 0 && len(gitRepos) == 0 {
		return nil, fmt.Errorf("no fleet.yaml or Fleet GitRepo manifest found")
	}

	if len(fleetFiles) == 0 && len(gitRepos) > 0 {
		for _, gr := range gitRepos {
			res.Specs = append(res.Specs, parseStandaloneGitRepo(gr))
		}
		return res, nil
	}

	var companionGitRepo map[string]any
	if len(gitRepos) > 0 {
		companionGitRepo = gitRepos[0]
	}

	for _, ff := range fleetFiles {
		docs, err := yamlutil.SplitYAMLDocuments(ff.Content)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", ff.Path, err)
		}
		if len(docs) == 0 {
			continue
		}
		raw := docs[0]
		bundleDir := path.Dir(path.Clean(filepath.ToSlash(ff.Path)))

		name := yamlutil.GetString(raw, "name")
		if name == "" && companionGitRepo != nil {
			md, _ := yamlutil.GetMap(companionGitRepo, "metadata")
			name = yamlutil.GetString(md, "name")
		}
		if name == "" {
			if bundleDir != "." && bundleDir != "/" {
				name = path.Base(bundleDir)
			} else {
				name = "app"
			}
		}

		controllerNS := ""
		var gitRepoURL, gitBranch, gitPath, authSecret, interval string
		var insecureTLS bool
		if companionGitRepo != nil {
			md, _ := yamlutil.GetMap(companionGitRepo, "metadata")
			if ns := yamlutil.GetString(md, "namespace"); ns != "" && ns != defaultNamespace {
				controllerNS = ns
			}
			grSpec, _ := yamlutil.GetMap(companionGitRepo, "spec")
			gitRepoURL = yamlutil.GetString(grSpec, "repo")
			gitBranch = yamlutil.GetString(grSpec, "branch")
			if paths := yamlutil.GetStringSlice(grSpec, "paths"); len(paths) > 0 {
				gitPath = paths[0]
			}
			authSecret = yamlutil.GetString(grSpec, "helmSecretName")
			interval = yamlutil.GetString(grSpec, "pollingInterval")
			insecureTLS, _ = yamlutil.GetBool(grSpec, "insecureSkipTLSVerify")
		}

		spec := parseBundleCommon(name, controllerNS, bundleDir, raw, fileLookup, gitRepoURL, gitBranch, gitPath, &res.Diagnostics)
		spec.Labels = yamlutil.GetStringMap(raw, "labels")
		if authSecret != "" && spec.Source.AuthSecretRef == "" {
			spec.Source.AuthSecretRef = authSecret
		}
		if insecureTLS {
			spec.Source.InsecureSkipTLS = true
		}
		if interval != "" {
			spec.Sync.Interval = interval
		}
		spec.Targets = parseTargets(yamlutil.GetSlice(raw, "targetCustomizations"))
		spec.SourceFormat = ir.FormatFleetBundle
		res.Specs = append(res.Specs, spec)
	}

	if len(res.Specs) == 0 {
		return nil, fmt.Errorf("fleet.yaml contained no deployment configuration")
	}
	return res, nil
}

func parseStandaloneGitRepo(doc map[string]any) *ir.DeploymentSpec {
	md, _ := yamlutil.GetMap(doc, "metadata")
	grSpec, _ := yamlutil.GetMap(doc, "spec")

	name := yamlutil.GetString(md, "name")
	if name == "" {
		name = "app"
	}
	controllerNS := yamlutil.GetString(md, "namespace")
	if controllerNS == defaultNamespace {
		controllerNS = ""
	}
	gitPath := "."
	if paths := yamlutil.GetStringSlice(grSpec, "paths"); len(paths) > 0 && strings.TrimSpace(paths[0]) != "" {
		gitPath = paths[0]
	}

	interval := yamlutil.GetString(grSpec, "pollingInterval")
	if interval == "" {
		interval = "10m"
	}
	sync := ir.SyncPolicy{
		Interval:  interval,
		Automated: true,
	}
	if cd, ok := yamlutil.GetMap(grSpec, "correctDrift"); ok {
		if enabled, set := yamlutil.GetBool(cd, "enabled"); set && enabled {
			sync.SelfHeal = true
			sync.Prune = true
		}
	}
	insecureTLS, _ := yamlutil.GetBool(grSpec, "insecureSkipTLSVerify")

	return &ir.DeploymentSpec{
		Name:                name,
		WorkloadKind:        ir.WorkloadRawYAML,
		TargetNamespace:     yamlutil.GetString(grSpec, "targetNamespace"),
		ControllerNamespace: controllerNS,
		Labels:              yamlutil.GetStringMap(md, "labels"),
		Annotations:         yamlutil.GetStringMap(md, "annotations"),
		Source: ir.ChartSource{
			Kind:            ir.SourceGit,
			RepoURL:         yamlutil.GetString(grSpec, "repo"),
			GitRef:          yamlutil.GetString(grSpec, "branch"),
			GitPath:         gitPath,
			AuthSecretRef:   yamlutil.GetString(grSpec, "helmSecretName"),
			InsecureSkipTLS: insecureTLS,
		},
		Sync:         sync,
		Targets:      parseTargets(yamlutil.GetSlice(grSpec, "targets")),
		SourceFormat: ir.FormatFleetBundle,
	}
}

// Detect reports whether input files include a Rancher Fleet HelmOp CRD manifest.
func (a *HelmOpAdapter) Detect(files []ir.InputFile) bool {
	for _, f := range files {
		docs, err := yamlutil.SplitYAMLDocuments(f.Content)
		if err != nil {
			continue
		}
		for _, doc := range docs {
			if yamlutil.GetString(doc, "apiVersion") == "fleet.cattle.io/v1alpha1" &&
				yamlutil.GetString(doc, "kind") == "HelmOp" {
				return true
			}
		}
	}
	return false
}

// Parse converts Rancher Fleet HelmOp manifests into canonical DeploymentSpecs.
func (a *HelmOpAdapter) Parse(files []ir.InputFile) (*ir.ParseResult, error) {
	res := &ir.ParseResult{SourceFormat: ir.FormatFleetHelmOp}
	fileLookup := make(map[string]ir.InputFile, len(files))
	for _, f := range files {
		fileLookup[path.Clean(filepath.ToSlash(f.Path))] = f
	}

	for _, f := range files {
		docs, err := yamlutil.SplitYAMLDocuments(f.Content)
		if err != nil {
			res.Diagnostics.Add(ir.SeverityWarning, "YAML_PARSE_SKIPPED", f.Path, err.Error(), "")
			continue
		}
		for _, doc := range docs {
			if yamlutil.GetString(doc, "apiVersion") != "fleet.cattle.io/v1alpha1" ||
				yamlutil.GetString(doc, "kind") != "HelmOp" {
				continue
			}

			md, _ := yamlutil.GetMap(doc, "metadata")
			specMap, _ := yamlutil.GetMap(doc, "spec")
			name := yamlutil.GetString(md, "name")
			if name == "" {
				name = "app"
			}
			controllerNS := yamlutil.GetString(md, "namespace")
			if controllerNS == defaultNamespace {
				controllerNS = ""
			}

			bundleDir := path.Dir(path.Clean(filepath.ToSlash(f.Path)))
			spec := parseBundleCommon(name, controllerNS, bundleDir, specMap, fileLookup, "", "", "", &res.Diagnostics)
			spec.Labels = yamlutil.GetStringMap(specMap, "labels")
			if len(spec.Labels) == 0 {
				spec.Labels = yamlutil.GetStringMap(md, "labels")
			}
			spec.Annotations = yamlutil.GetStringMap(md, "annotations")
			if iv := yamlutil.GetString(specMap, "pollingInterval"); iv != "" {
				spec.Sync.Interval = iv
			}
			if secret := yamlutil.GetString(specMap, "helmSecretName"); secret != "" {
				spec.Source.AuthSecretRef = secret
			}
			if insec, set := yamlutil.GetBool(specMap, "insecureSkipTLSVerify"); set && insec {
				spec.Source.InsecureSkipTLS = true
			}
			spec.Targets = parseTargets(yamlutil.GetSlice(specMap, "targets"))
			spec.SourceFormat = ir.FormatFleetHelmOp
			res.Specs = append(res.Specs, spec)
		}
	}

	if len(res.Specs) == 0 {
		return nil, fmt.Errorf("no Fleet HelmOp manifests found")
	}
	return res, nil
}

func combineBundleGitPath(gitPath, subDir string) string {
	gp := strings.TrimSpace(gitPath)
	sd := strings.TrimSpace(subDir)
	cleanSub := ""
	if sd != "" && path.Clean(sd) != "." {
		cleanSub = strings.TrimPrefix(path.Clean(sd), "./")
	}
	if gp == "" || path.Clean(gp) == "." {
		if cleanSub != "" {
			return cleanSub
		}
		return "."
	}
	cleanGP := strings.TrimPrefix(path.Clean(gp), "./")
	if cleanSub != "" {
		return path.Clean(path.Join(cleanGP, cleanSub))
	}
	return cleanGP
}

func parseBundleCommon(
	name, controllerNS, bundleDir string,
	m map[string]any,
	fileLookup map[string]ir.InputFile,
	gitRepoURL, gitBranch, gitPath string,
	diags *ir.Diagnostics,
) *ir.DeploymentSpec {
	targetNS := yamlutil.GetString(m, "defaultNamespace")
	if targetNS == "" {
		targetNS = yamlutil.GetString(m, "namespace")
	}
	createNS, _ := yamlutil.GetBool(m, "createNamespace")
	paused, _ := yamlutil.GetBool(m, "paused")

	sync := ir.SyncPolicy{
		Interval:        "10m",
		CreateNamespace: createNS,
		Automated:       !paused,
		ServerSideApply: true,
	}

	if cd, ok := yamlutil.GetMap(m, "correctDrift"); ok {
		if enabled, set := yamlutil.GetBool(cd, "enabled"); set && enabled {
			sync.SelfHeal = true
			sync.Prune = true
		}
	}

	helmMap, hasHelm := yamlutil.GetMap(m, "helm")
	kustMap, hasKust := yamlutil.GetMap(m, "kustomize")
	yamlMap, hasYAML := yamlutil.GetMap(m, "yaml")

	var (
		releaseName         string
		source              ir.ChartSource
		mergedValues        map[string]any
		remainingValueFiles []string
		valuesFrom          []ir.ValuesFromRef
		workloadKind        = ir.WorkloadHelm
		rawYAMLOpts         *ir.RawYAMLOptions
	)

	switch {
	case hasHelm && len(helmMap) > 0:
		releaseName = yamlutil.GetString(helmMap, "releaseName")
		repo := yamlutil.GetString(helmMap, "repo")
		chart := yamlutil.GetString(helmMap, "chart")
		version := yamlutil.GetString(helmMap, "version")

		if b, set := yamlutil.GetBool(helmMap, "atomic"); set && b {
			sync.Atomic = true
		}
		if b, set := yamlutil.GetBool(helmMap, "force"); set && b {
			sync.Force = true
		}
		if b, set := yamlutil.GetBool(helmMap, "skipSchemaValidation"); set && b {
			sync.SkipSchemaValidation = true
		}
		if b, set := yamlutil.GetBool(helmMap, "waitForJobs"); set && b {
			w := true
			sync.Wait = &w
		}
		if sec, set := yamlutil.GetInt(helmMap, "timeoutSeconds"); set && sec > 0 {
			sync.Timeout = yamlutil.DurationStringFromSeconds(sec)
		}

		switch {
		case strings.HasPrefix(repo, "oci://"):
			combined := strings.TrimRight(repo, "/")
			if chart != "" && !strings.HasSuffix(combined, "/"+chart) {
				combined += "/" + strings.TrimLeft(chart, "/")
			}
			source = parseFleetOCI(combined, version, diags)
		case strings.HasPrefix(chart, "oci://"):
			source = parseFleetOCI(chart, version, diags)
		case repo != "":
			source = ir.ChartSource{
				Kind:    ir.SourceHelmRepo,
				RepoURL: repo,
				Chart:   chart,
				Version: version,
			}
		case gitRepoURL != "":
			gp := combineBundleGitPath(gitPath, chart)
			source = ir.ChartSource{
				Kind:    ir.SourceGit,
				RepoURL: gitRepoURL,
				GitRef:  gitBranch,
				GitPath: gp,
			}
		default:
			localChart := chart
			if localChart == "" {
				localChart = "."
			}
			source = ir.ChartSource{
				Kind:      ir.SourceLocal,
				Chart:     name,
				Version:   version,
				LocalPath: localChart,
			}
			diags.Add(ir.SeverityWarning, "FLEET_LOCAL_CHART_PATH", "helm.chart",
				fmt.Sprintf("Bundle uses local chart path %q without a GitRepo URL; supply a remote Helm/OCI/Git URL to target Flux or Argo CD.", localChart), "")
		}

		mergedValues = map[string]any{}
		for _, vf := range yamlutil.GetStringSlice(helmMap, "valuesFiles") {
			joined := vf
			if bundleDir != "." && bundleDir != "/" {
				joined = path.Clean(path.Join(bundleDir, vf))
			} else {
				joined = path.Clean(vf)
			}
			if sibFile, ok := fileLookup[joined]; ok {
				var parsed map[string]any
				if err := yaml.Unmarshal(sibFile.Content, &parsed); err == nil && len(parsed) > 0 {
					mergedValues = ir.DeepMergeMaps(mergedValues, parsed)
					diags.Add(ir.SeverityInfo, "FLEET_LOCAL_VALUES_FILE_INLINED", "helm.valuesFiles",
						fmt.Sprintf("Inlined sibling values file %q into canonical values.", vf), "")
					continue
				}
			}
			remainingValueFiles = append(remainingValueFiles, vf)
		}
		if inlineVals, ok := yamlutil.GetMap(helmMap, "values"); ok && len(inlineVals) > 0 {
			mergedValues = ir.DeepMergeMaps(mergedValues, inlineVals)
		}
		if len(mergedValues) == 0 {
			mergedValues = nil
		}
		valuesFrom = parseFleetValuesFrom(helmMap)

	case hasKust:
		workloadKind = ir.WorkloadKustomize
		kdir := strings.TrimSpace(yamlutil.GetString(kustMap, "dir"))
		combinedPath := combineBundleGitPath(gitPath, kdir)
		if gitRepoURL != "" {
			source = ir.ChartSource{
				Kind:    ir.SourceGit,
				RepoURL: gitRepoURL,
				GitRef:  gitBranch,
				GitPath: combinedPath,
			}
		} else {
			source = ir.ChartSource{
				Kind:      ir.SourceLocal,
				Chart:     name,
				LocalPath: combinedPath,
			}
			diags.Add(ir.SeverityWarning, "FLEET_LOCAL_KUSTOMIZE_PATH", "kustomize.dir",
				fmt.Sprintf("Bundle uses local kustomize dir %q without a GitRepo URL; supply a Git repo URL to target Flux or Argo CD.", combinedPath), "")
		}

	default:
		workloadKind = ir.WorkloadRawYAML
		if hasYAML {
			if overlays := yamlutil.GetStringSlice(yamlMap, "overlays"); len(overlays) > 0 {
				rawYAMLOpts = &ir.RawYAMLOptions{Overlays: overlays}
			}
		}
		combinedPath := combineBundleGitPath(gitPath, "")
		if gitRepoURL != "" {
			source = ir.ChartSource{
				Kind:    ir.SourceGit,
				RepoURL: gitRepoURL,
				GitRef:  gitBranch,
				GitPath: combinedPath,
			}
		} else {
			source = ir.ChartSource{
				Kind:      ir.SourceLocal,
				Chart:     name,
				LocalPath: combinedPath,
			}
			diags.Add(ir.SeverityWarning, "FLEET_LOCAL_YAML_PATH", "fleet.yaml",
				fmt.Sprintf("Bundle uses local YAML path %q without a GitRepo URL; supply a Git repo URL to target Flux or Argo CD.", combinedPath), "")
		}
	}

	dependsOn := parseFleetDependsOn(m)
	ignoreDiffs := parseFleetComparePatches(m)

	return &ir.DeploymentSpec{
		Name:                name,
		ReleaseName:         releaseName,
		WorkloadKind:        workloadKind,
		TargetNamespace:     targetNS,
		ControllerNamespace: controllerNS,
		Source:              source,
		RawYAML:             rawYAMLOpts,
		Values:              mergedValues,
		ValuesFiles:         remainingValueFiles,
		ValuesFrom:          valuesFrom,
		Sync:                sync,
		DependsOn:           dependsOn,
		IgnoreDifferences:   ignoreDiffs,
	}
}

func parseFleetOCI(rawURI, version string, diags *ir.Diagnostics) ir.ChartSource {
	reg, repoPath, chart, err := ir.ParseOCIReference(rawURI)
	if err != nil {
		diags.Add(ir.SeverityWarning, "FLEET_INVALID_OCI_URL", "helm.repo", err.Error(), "")
		return ir.ChartSource{Kind: ir.SourceOCI, Version: version}
	}
	return ir.ChartSource{
		Kind:           ir.SourceOCI,
		Registry:       reg,
		RepositoryPath: repoPath,
		Chart:          chart,
		Version:        version,
	}
}

func parseFleetValuesFrom(helmMap map[string]any) []ir.ValuesFromRef {
	raw := yamlutil.GetSlice(helmMap, "valuesFrom")
	if len(raw) == 0 {
		return nil
	}
	var out []ir.ValuesFromRef
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if cm, ok := yamlutil.GetMap(m, "configMapKeyRef"); ok {
			out = append(out, ir.ValuesFromRef{
				Kind:      "ConfigMap",
				Name:      yamlutil.GetString(cm, "name"),
				Namespace: yamlutil.GetString(cm, "namespace"),
				ValuesKey: yamlutil.GetString(cm, "key"),
			})
		}
		if sec, ok := yamlutil.GetMap(m, "secretKeyRef"); ok {
			out = append(out, ir.ValuesFromRef{
				Kind:      "Secret",
				Name:      yamlutil.GetString(sec, "name"),
				Namespace: yamlutil.GetString(sec, "namespace"),
				ValuesKey: yamlutil.GetString(sec, "key"),
			})
		}
	}
	return out
}

func parseFleetDependsOn(m map[string]any) []ir.Dependency {
	raw := yamlutil.GetSlice(m, "dependsOn")
	if len(raw) == 0 {
		return nil
	}
	var out []ir.Dependency
	for _, item := range raw {
		dep, ok := item.(map[string]any)
		if !ok {
			continue
		}
		depName := yamlutil.GetString(dep, "name")
		if depName != "" {
			out = append(out, ir.Dependency{Name: depName})
		}
	}
	return out
}

func parseFleetComparePatches(m map[string]any) []ir.IgnoreRule {
	diffMap, ok := yamlutil.GetMap(m, "diff")
	if !ok {
		return nil
	}
	var out []ir.IgnoreRule
	for _, item := range yamlutil.GetSlice(diffMap, "comparePatches") {
		p, ok := item.(map[string]any)
		if !ok {
			continue
		}
		apiVer := yamlutil.GetString(p, "apiVersion")
		group := ""
		version := ""
		if g, v, found := strings.Cut(apiVer, "/"); found {
			group = g
			version = v
		} else if isK8sAPIVersion(apiVer) {
			version = apiVer
		} else {
			group = apiVer
		}
		out = append(out, ir.IgnoreRule{
			Group:        group,
			Version:      version,
			Kind:         yamlutil.GetString(p, "kind"),
			Name:         yamlutil.GetString(p, "name"),
			Namespace:    yamlutil.GetString(p, "namespace"),
			JSONPointers: yamlutil.GetStringSlice(p, "jsonPointers"),
		})
	}
	return out
}

func isK8sAPIVersion(s string) bool {
	if len(s) < 2 || s[0] != 'v' || s[1] < '0' || s[1] > '9' {
		return false
	}
	return !strings.Contains(s, ".")
}

func parseTargets(raw []any) []ir.TargetOverride {
	if len(raw) == 0 {
		return nil
	}
	var out []ir.TargetOverride
	for _, item := range raw {
		t, ok := item.(map[string]any)
		if !ok {
			continue
		}
		override := ir.TargetOverride{
			Name:         yamlutil.GetString(t, "name"),
			ClusterName:  yamlutil.GetString(t, "clusterName"),
			ClusterGroup: yamlutil.GetString(t, "clusterGroup"),
			Namespace:    yamlutil.GetString(t, "defaultNamespace"),
		}
		if override.Namespace == "" {
			override.Namespace = yamlutil.GetString(t, "namespace")
		}
		if cs, ok := yamlutil.GetMap(t, "clusterSelector"); ok {
			matchLabels := yamlutil.GetStringMap(cs, "matchLabels")
			if len(matchLabels) > 0 {
				override.ClusterSelector = matchLabels
			} else if len(cs) == 0 {
				override.MatchAll = true
			}
		}
		if helmMap, ok := yamlutil.GetMap(t, "helm"); ok {
			if vals, ok := yamlutil.GetMap(helmMap, "values"); ok && len(vals) > 0 {
				override.Values = vals
			}
		}
		out = append(out, override)
	}
	return out
}
