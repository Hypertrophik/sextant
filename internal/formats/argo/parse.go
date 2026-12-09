package argo

import (
	"encoding/base64"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"

	"sextant/internal/formats/yamlutil"
	"sextant/internal/ir"
)

type repoSecretInfo struct {
	name      string
	enableOCI bool
}

// Detect reports whether the input files contain an Argo CD Application or ApplicationSet manifest.
func (a *Adapter) Detect(files []ir.InputFile) bool {
	for _, f := range files {
		docs, err := yamlutil.SplitYAMLDocuments(f.Content)
		if err != nil {
			continue
		}
		for _, doc := range docs {
			apiVer := yamlutil.GetString(doc, "apiVersion")
			kind := yamlutil.GetString(doc, "kind")
			if apiVer == "argoproj.io/v1alpha1" && (kind == "Application" || kind == "ApplicationSet") {
				return true
			}
		}
	}
	return false
}

// Parse converts Argo CD Application and ApplicationSet manifests into canonical DeploymentSpecs.
func (a *Adapter) Parse(files []ir.InputFile) (*ir.ParseResult, error) {
	res := &ir.ParseResult{SourceFormat: ir.FormatArgo}
	repoSecrets := make(map[string]repoSecretInfo)

	type parsedDoc struct {
		path string
		kind string
		raw  map[string]any
	}
	var appDocs []parsedDoc

	for _, f := range files {
		docs, err := yamlutil.SplitYAMLDocuments(f.Content)
		if err != nil {
			res.Diagnostics.Add(ir.SeverityWarning, "YAML_PARSE_SKIPPED", f.Path, err.Error(), "")
			continue
		}
		for _, doc := range docs {
			apiVer := yamlutil.GetString(doc, "apiVersion")
			kind := yamlutil.GetString(doc, "kind")
			if kind == "Secret" && (apiVer == "v1" || apiVer == "") {
				if info, repoURL, ok := extractRepoSecret(doc); ok {
					repoSecrets[strings.TrimRight(repoURL, "/")] = info
				}
				continue
			}
			if apiVer == "argoproj.io/v1alpha1" && (kind == "Application" || kind == "ApplicationSet") {
				appDocs = append(appDocs, parsedDoc{path: f.Path, kind: kind, raw: doc})
			}
		}
	}

	if len(appDocs) == 0 {
		return nil, fmt.Errorf("no Argo CD Application or ApplicationSet manifests found")
	}

	for _, doc := range appDocs {
		if doc.kind == "Application" {
			md, _ := yamlutil.GetMap(doc.raw, "metadata")
			specMap, _ := yamlutil.GetMap(doc.raw, "spec")
			name := yamlutil.GetString(md, "name")
			if name == "" {
				name = "app"
			}
			ctrlNS := yamlutil.GetString(md, "namespace")
			if ctrlNS == defaultNamespace {
				ctrlNS = ""
			}
			spec := parseApplicationSpec(
				name,
				ctrlNS,
				yamlutil.GetStringMap(md, "labels"),
				yamlutil.GetStringMap(md, "annotations"),
				specMap,
				nil,
				repoSecrets,
				&res.Diagnostics,
			)
			res.Specs = append(res.Specs, spec)
			continue
		}

		// ApplicationSet
		md, _ := yamlutil.GetMap(doc.raw, "metadata")
		setSpec, _ := yamlutil.GetMap(doc.raw, "spec")
		tpl, _ := yamlutil.GetMap(setSpec, "template")
		tplMD, _ := yamlutil.GetMap(tpl, "metadata")
		tplSpec, _ := yamlutil.GetMap(tpl, "spec")

		name := yamlutil.GetString(md, "name")
		if name == "" {
			name = strings.TrimPrefix(yamlutil.GetString(tplMD, "name"), "{{name}}-")
		}
		if name == "" {
			name = "app"
		}
		ctrlNS := yamlutil.GetString(md, "namespace")
		if ctrlNS == "" {
			ctrlNS = yamlutil.GetString(tplMD, "namespace")
		}
		if ctrlNS == defaultNamespace {
			ctrlNS = ""
		}

		targets := parseAppSetGenerators(setSpec, &res.Diagnostics)
		labels := yamlutil.GetStringMap(tplMD, "labels")
		if len(labels) == 0 {
			labels = yamlutil.GetStringMap(md, "labels")
		}
		spec := parseApplicationSpec(
			name,
			ctrlNS,
			labels,
			yamlutil.GetStringMap(tplMD, "annotations"),
			tplSpec,
			targets,
			repoSecrets,
			&res.Diagnostics,
		)
		res.Specs = append(res.Specs, spec)
	}

	return res, nil
}

func extractRepoSecret(doc map[string]any) (repoSecretInfo, string, bool) {
	md, _ := yamlutil.GetMap(doc, "metadata")
	labels := yamlutil.GetStringMap(md, "labels")
	if labels["argocd.argoproj.io/secret-type"] != "repository" {
		return repoSecretInfo{}, "", false
	}

	urlVal := ""
	enableOCI := false
	if sd, ok := yamlutil.GetMap(doc, "stringData"); ok {
		urlVal = yamlutil.GetString(sd, "url")
		enableOCI = strings.EqualFold(yamlutil.GetString(sd, "enableOCI"), "true")
	}
	if urlVal == "" {
		if data, ok := yamlutil.GetMap(doc, "data"); ok {
			if rawB64 := yamlutil.GetString(data, "url"); rawB64 != "" {
				if dec, err := base64.StdEncoding.DecodeString(rawB64); err == nil {
					urlVal = strings.TrimSpace(string(dec))
				}
			}
			if rawOCI := yamlutil.GetString(data, "enableOCI"); rawOCI != "" {
				if dec, err := base64.StdEncoding.DecodeString(rawOCI); err == nil {
					enableOCI = strings.EqualFold(strings.TrimSpace(string(dec)), "true")
				}
			}
		}
	}
	if urlVal == "" {
		return repoSecretInfo{}, "", false
	}
	return repoSecretInfo{
		name:      yamlutil.GetString(md, "name"),
		enableOCI: enableOCI,
	}, urlVal, true
}

func parseApplicationSpec(
	name, ctrlNS string,
	labels, annotations map[string]string,
	appSpec map[string]any,
	targets []ir.TargetOverride,
	repoSecrets map[string]repoSecretInfo,
	diags *ir.Diagnostics,
) *ir.DeploymentSpec {
	srcMap, refNames := pickPrimarySource(appSpec, diags)
	repoURL := yamlutil.GetString(srcMap, "repoURL")
	chartName := yamlutil.GetString(srcMap, "chart")
	gitPath := yamlutil.GetString(srcMap, "path")
	rev := yamlutil.GetString(srcMap, "targetRevision")

	secInfo, hasSecret := repoSecrets[strings.TrimRight(repoURL, "/")]
	helmMap, hasHelm := yamlutil.GetMap(srcMap, "helm")
	kustMap, hasKust := yamlutil.GetMap(srcMap, "kustomize")
	dirMap, hasDir := yamlutil.GetMap(srcMap, "directory")

	var (
		source        ir.ChartSource
		workloadKind  = ir.WorkloadHelm
		kustomizeOpts *ir.KustomizeOptions
		rawYAMLOpts   *ir.RawYAMLOptions
		unmapped      map[string]any
		releaseName   string
		valueFiles    []string
		valuesMap     map[string]any
	)

	if chartName != "" {
		isOCI := strings.HasPrefix(repoURL, "oci://") ||
			(!strings.HasPrefix(repoURL, "http://") && !strings.HasPrefix(repoURL, "https://")) ||
			secInfo.enableOCI
		if isOCI {
			ociBase := strings.TrimRight(strings.TrimPrefix(repoURL, "oci://"), "/")
			combined := "oci://" + ociBase + "/" + strings.TrimLeft(chartName, "/")
			reg, repoPath, parsedChart, err := ir.ParseOCIReference(combined)
			if err != nil {
				diags.Add(ir.SeverityWarning, "ARGO_INVALID_OCI_URL", "spec.source.repoURL", err.Error(), "")
				source = ir.ChartSource{Kind: ir.SourceOCI, Chart: chartName, Version: rev}
			} else {
				source = ir.ChartSource{
					Kind:           ir.SourceOCI,
					Registry:       reg,
					RepositoryPath: repoPath,
					Chart:          parsedChart,
					Version:        rev,
				}
			}
		} else {
			source = ir.ChartSource{
				Kind:    ir.SourceHelmRepo,
				RepoURL: repoURL,
				Chart:   chartName,
				Version: rev,
			}
		}
	} else {
		cleanPath := strings.TrimSpace(gitPath)
		if cleanPath == "" {
			cleanPath = "."
		}
		if strings.HasPrefix(repoURL, "oci://") {
			reg, repoPath, parsedChart, err := ir.ParseOCIReference(repoURL)
			if err != nil {
				diags.Add(ir.SeverityWarning, "ARGO_INVALID_OCI_URL", "spec.source.repoURL", err.Error(), "")
				source = ir.ChartSource{Kind: ir.SourceOCI, GitPath: cleanPath, Version: rev}
			} else {
				source = ir.ChartSource{
					Kind:           ir.SourceOCI,
					Registry:       reg,
					RepositoryPath: repoPath,
					Chart:          parsedChart,
					GitPath:        cleanPath,
					Version:        rev,
				}
			}
		} else {
			source = ir.ChartSource{
				Kind:    ir.SourceGit,
				RepoURL: repoURL,
				GitPath: cleanPath,
				GitRef:  rev,
			}
		}

		switch {
		case hasHelm && len(helmMap) > 0:
			workloadKind = ir.WorkloadHelm
		case hasKust:
			workloadKind = ir.WorkloadKustomize
			kopts := ir.KustomizeOptions{
				NamePrefix:        yamlutil.GetString(kustMap, "namePrefix"),
				NameSuffix:        yamlutil.GetString(kustMap, "nameSuffix"),
				CommonLabels:      yamlutil.GetStringMap(kustMap, "commonLabels"),
				CommonAnnotations: yamlutil.GetStringMap(kustMap, "commonAnnotations"),
				Components:        yamlutil.GetStringSlice(kustMap, "components"),
			}
			for _, rawImg := range yamlutil.GetStringSlice(kustMap, "images") {
				if parsed := ir.ParseArgoImage(rawImg); parsed.Name != "" {
					kopts.Images = append(kopts.Images, parsed)
				}
			}
			if !kopts.IsEmpty() {
				kustomizeOpts = &kopts
			}
			for _, field := range []string{"patches", "replicas"} {
				if val, exists := kustMap[field]; exists && val != nil {
					if unmapped == nil {
						unmapped = map[string]any{}
					}
					unmapped["kustomize."+field] = val
				}
			}
			if len(unmapped) > 0 {
				diags.Add(ir.SeverityLossy, "ARGO_KUSTOMIZE_UNMAPPED_FIELDS", "spec.source.kustomize",
					"Argo Kustomize patches/replicas cannot be automatically translated to all target formats.",
					"Apply patches or replica counts directly in kustomization.yaml or target patches.")
			}
		case hasDir:
			workloadKind = ir.WorkloadRawYAML
			rec, _ := yamlutil.GetBool(dirMap, "recurse")
			ropts := ir.RawYAMLOptions{
				Recurse: rec,
				Include: yamlutil.GetString(dirMap, "include"),
				Exclude: yamlutil.GetString(dirMap, "exclude"),
			}
			if !ropts.IsEmpty() {
				rawYAMLOpts = &ropts
			}
			if js, ok := yamlutil.GetMap(dirMap, "jsonnet"); ok && len(js) > 0 {
				if unmapped == nil {
					unmapped = map[string]any{}
				}
				unmapped["directory.jsonnet"] = js
				diags.Add(ir.SeverityLossy, "ARGO_JSONNET_UNSUPPORTED", "spec.source.directory.jsonnet",
					"Argo CD Jsonnet parameters have no direct equivalent in Flux or Rancher Fleet.",
					"Render Jsonnet manifests in CI before committing.")
			}
		default:
			workloadKind = ir.WorkloadRawYAML
			diags.Add(ir.SeverityInfo, "ARGO_GIT_PATH_INFERRED_YAML", "spec.source.path",
				"Argo CD Git Application without helm/kustomize blocks normalized to raw YAML directory workload.", "")
		}
	}

	if hasSecret && secInfo.name != "" {
		source.AuthSecretRef = secInfo.name
	}

	sync := ir.SyncPolicy{
		Interval: "10m",
	}
	if workloadKind == ir.WorkloadHelm {
		releaseName = yamlutil.GetString(helmMap, "releaseName")
		valueFiles = normalizeMultiSourceValueFiles(yamlutil.GetStringSlice(helmMap, "valueFiles"), refNames)
		valuesMap = parseArgoHelmValues(helmMap, diags)
		if skipCrds, set := yamlutil.GetBool(helmMap, "skipCrds"); set && skipCrds {
			sync.CRDPolicy = ir.CRDPolicySkip
		}
		if skipSchema, set := yamlutil.GetBool(helmMap, "skipSchemaValidation"); set && skipSchema {
			sync.SkipSchemaValidation = true
		}
	}

	parseArgoSyncPolicy(appSpec, &sync)
	ignoreDiffs := parseArgoIgnoreDiffs(appSpec)

	destMap, _ := yamlutil.GetMap(appSpec, "destination")
	destServer := yamlutil.GetString(destMap, "server")
	destName := yamlutil.GetString(destMap, "name")
	targetNS := yamlutil.GetString(destMap, "namespace")
	if strings.HasPrefix(targetNS, "{{") {
		targetNS = ""
	}
	if targetNS == "" && len(targets) > 0 {
		commonNS := targets[0].Namespace
		if commonNS != "" {
			allSame := true
			for _, t := range targets[1:] {
				if t.Namespace != commonNS {
					allSame = false
					break
				}
			}
			if allSame {
				targetNS = commonNS
				for i := range targets {
					targets[i].Namespace = ""
				}
			}
		}
	}
	if strings.HasPrefix(destName, "{{") {
		destName = ""
	}
	if strings.HasPrefix(destServer, "{{") {
		destServer = ""
	}

	if wave := annotations["argocd.argoproj.io/sync-wave"]; wave != "" && wave != "0" {
		diags.Add(ir.SeverityInfo, "ARGO_SYNC_WAVE_DETECTED", "metadata.annotations",
			fmt.Sprintf("Argo sync-wave %q does not identify a specific upstream dependency name; configure dependsOn manually if ordering is needed.", wave), "")
	}

	return &ir.DeploymentSpec{
		Name:                   name,
		ReleaseName:            releaseName,
		WorkloadKind:           workloadKind,
		TargetNamespace:        targetNS,
		ControllerNamespace:    ctrlNS,
		Labels:                 labels,
		Annotations:            annotations,
		Source:                 source,
		Kustomize:              kustomizeOpts,
		RawYAML:                rawYAMLOpts,
		Values:                 valuesMap,
		ValuesFiles:            valueFiles,
		Sync:                   sync,
		DestinationServer:      destServer,
		DestinationClusterName: destName,
		Targets:                targets,
		IgnoreDifferences:      ignoreDiffs,
		SourceFormat:           ir.FormatArgo,
		Unmapped:               unmapped,
	}
}

func pickPrimarySource(appSpec map[string]any, diags *ir.Diagnostics) (map[string]any, []string) {
	if src, ok := yamlutil.GetMap(appSpec, "source"); ok {
		return src, nil
	}
	sources := yamlutil.GetSlice(appSpec, "sources")
	if len(sources) == 0 {
		return nil, nil
	}

	var primary map[string]any
	var refNames []string
	for _, raw := range sources {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if ref := yamlutil.GetString(m, "ref"); ref != "" {
			refNames = append(refNames, ref)
		}
		if primary == nil {
			if yamlutil.GetString(m, "chart") != "" || yamlutil.GetString(m, "path") != "" {
				if _, hasHelm := yamlutil.GetMap(m, "helm"); hasHelm || yamlutil.GetString(m, "ref") == "" {
					primary = m
				}
			}
		}
	}
	if primary == nil {
		if first, ok := sources[0].(map[string]any); ok {
			primary = first
		}
	}
	if len(sources) > 1 {
		diags.Add(ir.SeverityInfo, "ARGO_MULTISOURCE_NORMALIZED", "spec.sources",
			fmt.Sprintf("Normalized %d Argo CD sources into primary chart source; verify external $ref valuesFiles if targeting another tool.", len(sources)), "")
	}
	return primary, refNames
}

func normalizeMultiSourceValueFiles(files, refNames []string) []string {
	if len(files) == 0 {
		return nil
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		trimmed := f
		for _, ref := range refNames {
			prefix := "$" + ref + "/"
			if strings.HasPrefix(trimmed, prefix) {
				trimmed = strings.TrimPrefix(trimmed, prefix)
				break
			}
		}
		out = append(out, trimmed)
	}
	return out
}

func parseArgoHelmValues(helmMap map[string]any, diags *ir.Diagnostics) map[string]any {
	if len(helmMap) == 0 {
		return nil
	}
	merged := map[string]any{}

	// Argo precedence: parameters > valuesObject > values (legacy multiline YAML string).
	if rawValues := yamlutil.GetString(helmMap, "values"); rawValues != "" {
		var parsed map[string]any
		if err := yaml.Unmarshal([]byte(rawValues), &parsed); err != nil {
			diags.Add(ir.SeverityWarning, "ARGO_VALUES_YAML_INVALID", "spec.source.helm.values", err.Error(), "")
		} else if len(parsed) > 0 {
			merged = ir.DeepMergeMaps(merged, parsed)
		}
	}

	if valObj, ok := yamlutil.GetMap(helmMap, "valuesObject"); ok && len(valObj) > 0 {
		merged = ir.DeepMergeMaps(merged, valObj)
	}

	for _, rawParam := range yamlutil.GetSlice(helmMap, "parameters") {
		pm, ok := rawParam.(map[string]any)
		if !ok {
			continue
		}
		pName := yamlutil.GetString(pm, "name")
		if pName == "" {
			continue
		}
		valStr := ""
		if v, exists := pm["value"]; exists && v != nil {
			valStr = fmt.Sprint(v)
		}
		ir.SetNestedValue(merged, pName, valStr)
	}

	if len(merged) == 0 {
		return nil
	}
	return merged
}

func parseArgoSyncPolicy(appSpec map[string]any, sync *ir.SyncPolicy) {
	sp, ok := yamlutil.GetMap(appSpec, "syncPolicy")
	if !ok {
		return
	}
	if auto, ok := yamlutil.GetMap(sp, "automated"); ok {
		enabled, set := yamlutil.GetBool(auto, "enabled")
		if !set || enabled {
			sync.Automated = true
		}
		if prune, set := yamlutil.GetBool(auto, "prune"); set {
			sync.Prune = prune
		}
		if selfHeal, set := yamlutil.GetBool(auto, "selfHeal"); set {
			sync.SelfHeal = selfHeal
		}
	}

	for _, opt := range yamlutil.GetStringSlice(sp, "syncOptions") {
		switch strings.TrimSpace(opt) {
		case "CreateNamespace=true":
			sync.CreateNamespace = true
		case "ServerSideApply=true":
			sync.ServerSideApply = true
		case "Replace=true":
			if sync.CRDPolicy == ir.CRDPolicyDefault {
				sync.CRDPolicy = ir.CRDPolicyCreateReplace
			}
		}
	}

	if retry, ok := yamlutil.GetMap(sp, "retry"); ok {
		if limit, set := yamlutil.GetInt(retry, "limit"); set && limit > 0 {
			sync.Retries = limit
		}
	}
}

func parseArgoIgnoreDiffs(appSpec map[string]any) []ir.IgnoreRule {
	raw := yamlutil.GetSlice(appSpec, "ignoreDifferences")
	if len(raw) == 0 {
		return nil
	}
	var out []ir.IgnoreRule
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		kind := yamlutil.GetString(m, "kind")
		if kind == "" {
			continue
		}
		out = append(out, ir.IgnoreRule{
			Group:                 yamlutil.GetString(m, "group"),
			Kind:                  kind,
			Name:                  yamlutil.GetString(m, "name"),
			Namespace:             yamlutil.GetString(m, "namespace"),
			JSONPointers:          yamlutil.GetStringSlice(m, "jsonPointers"),
			JQPathExpressions:     yamlutil.GetStringSlice(m, "jqPathExpressions"),
			ManagedFieldsManagers: yamlutil.GetStringSlice(m, "managedFieldsManagers"),
		})
	}
	return out
}

func parseAppSetGenerators(setSpec map[string]any, diags *ir.Diagnostics) []ir.TargetOverride {
	gens := yamlutil.GetSlice(setSpec, "generators")
	if len(gens) == 0 {
		return nil
	}
	var targets []ir.TargetOverride
	for _, rawGen := range gens {
		genMap, ok := rawGen.(map[string]any)
		if !ok {
			continue
		}
		if listGen, ok := yamlutil.GetMap(genMap, "list"); ok {
			for _, rawEl := range yamlutil.GetSlice(listGen, "elements") {
				el, ok := rawEl.(map[string]any)
				if !ok {
					continue
				}
				targets = append(targets, ir.TargetOverride{
					Name:        yamlutil.GetString(el, "name"),
					ClusterName: yamlutil.GetString(el, "cluster"),
					Namespace:   yamlutil.GetString(el, "namespace"),
				})
			}
			continue
		}
		diags.Add(ir.SeverityWarning, "ARGO_APPSET_GENERATOR_PARTIAL", "spec.generators",
			"Non-list ApplicationSet generators cannot be expanded statically; review targets in output.", "")
	}
	return targets
}
