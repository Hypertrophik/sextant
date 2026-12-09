package flux

import (
	"fmt"
	"path"
	"strings"

	"sextant/internal/formats/yamlutil"
	"sextant/internal/ir"
)

type parsedDoc struct {
	filePath   string
	apiVersion string
	kind       string
	raw        map[string]any
}

// Detect reports whether the input files contain at least one Flux HelmRelease or Kustomization manifest.
func (a *Adapter) Detect(files []ir.InputFile) bool {
	for _, f := range files {
		docs, err := yamlutil.SplitYAMLDocuments(f.Content)
		if err != nil {
			continue
		}
		for _, doc := range docs {
			apiVer := yamlutil.GetString(doc, "apiVersion")
			kind := yamlutil.GetString(doc, "kind")
			if (kind == "HelmRelease" && strings.HasPrefix(apiVer, "helm.toolkit.fluxcd.io/")) ||
				(kind == "Kustomization" && strings.HasPrefix(apiVer, "kustomize.toolkit.fluxcd.io/")) {
				return true
			}
		}
	}
	return false
}

// Parse converts Flux v2 HelmRelease and Kustomization manifests plus companion sources into canonical DeploymentSpecs.
func (a *Adapter) Parse(files []ir.InputFile) (*ir.ParseResult, error) {
	res := &ir.ParseResult{SourceFormat: ir.FormatFlux}
	sourcesByExact := make(map[string]parsedDoc)
	sourcesByName := make(map[string]parsedDoc)
	var releases []parsedDoc
	var kustomizations []parsedDoc

	for _, f := range files {
		docs, err := yamlutil.SplitYAMLDocuments(f.Content)
		if err != nil {
			res.Diagnostics.Add(ir.SeverityWarning, "YAML_PARSE_SKIPPED", f.Path, err.Error(), "")
			continue
		}
		for _, doc := range docs {
			apiVer := yamlutil.GetString(doc, "apiVersion")
			kind := yamlutil.GetString(doc, "kind")
			pd := parsedDoc{
				filePath:   f.Path,
				apiVersion: apiVer,
				kind:       kind,
				raw:        doc,
			}
			if kind == "HelmRelease" && strings.HasPrefix(apiVer, "helm.toolkit.fluxcd.io/") {
				releases = append(releases, pd)
				continue
			}
			if kind == "Kustomization" && strings.HasPrefix(apiVer, "kustomize.toolkit.fluxcd.io/") {
				kustomizations = append(kustomizations, pd)
				continue
			}
			if strings.HasPrefix(apiVer, "source.toolkit.fluxcd.io/") &&
				(kind == "HelmRepository" || kind == "OCIRepository" || kind == "GitRepository") {
				md, _ := yamlutil.GetMap(doc, "metadata")
				name := yamlutil.GetString(md, "name")
				ns := yamlutil.GetString(md, "namespace")
				if name != "" {
					sourcesByExact[sourceKey(kind, ns, name)] = pd
					if _, exists := sourcesByName[sourceKey(kind, "", name)]; !exists {
						sourcesByName[sourceKey(kind, "", name)] = pd
					}
				}
			}
		}
	}

	if len(releases) == 0 && len(kustomizations) == 0 {
		return nil, fmt.Errorf("no Flux HelmRelease or Kustomization manifests found")
	}

	releaseNames := make(map[string]bool, len(releases))
	for _, hr := range releases {
		md, _ := yamlutil.GetMap(hr.raw, "metadata")
		if n := yamlutil.GetString(md, "name"); n != "" {
			releaseNames[n] = true
		}
		spec := parseHelmRelease(hr, sourcesByExact, sourcesByName, &res.Diagnostics)
		res.Specs = append(res.Specs, spec)
	}

	for _, k := range kustomizations {
		if len(releases) > 0 && isCompanionWrapperKustomization(k, releaseNames, sourcesByExact, sourcesByName) {
			md, _ := yamlutil.GetMap(k.raw, "metadata")
			res.Diagnostics.Add(ir.SeverityInfo, "FLUX_WRAPPER_KUSTOMIZATION_SKIPPED", k.filePath,
				fmt.Sprintf("Skipped companion wrapper Kustomization %q alongside HelmRelease manifests.", yamlutil.GetString(md, "name")), "")
			continue
		}
		res.Specs = append(res.Specs, parseKustomization(k, sourcesByExact, sourcesByName, &res.Diagnostics))
	}
	return res, nil
}

func isCompanionWrapperKustomization(k parsedDoc, releaseNames map[string]bool, byExact, byName map[string]parsedDoc) bool {
	md, _ := yamlutil.GetMap(k.raw, "metadata")
	kName := yamlutil.GetString(md, "name")
	if !releaseNames[kName] {
		return false
	}
	mdNS := yamlutil.GetString(md, "namespace")
	if mdNS == "" {
		mdNS = defaultNamespace
	}
	specMap, _ := yamlutil.GetMap(k.raw, "spec")
	srcRef, _ := yamlutil.GetMap(specMap, "sourceRef")
	refKind := yamlutil.GetString(srcRef, "kind")
	refName := yamlutil.GetString(srcRef, "name")
	refNS := yamlutil.GetString(srcRef, "namespace")
	if refNS == "" {
		refNS = mdNS
	}
	_, found := lookupSource(refKind, refNS, refName, byExact, byName)
	return !found
}

func parseKustomization(k parsedDoc, byExact, byName map[string]parsedDoc, diags *ir.Diagnostics) *ir.DeploymentSpec {
	md, _ := yamlutil.GetMap(k.raw, "metadata")
	specMap, _ := yamlutil.GetMap(k.raw, "spec")

	name := yamlutil.GetString(md, "name")
	if name == "" {
		name = "app"
	}
	mdNS := yamlutil.GetString(md, "namespace")
	if mdNS == "" {
		mdNS = defaultNamespace
	}
	controllerNS := mdNS
	if controllerNS == defaultNamespace {
		controllerNS = ""
	}
	targetNS := yamlutil.GetString(specMap, "targetNamespace")

	suspend, _ := yamlutil.GetBool(specMap, "suspend")
	prune, _ := yamlutil.GetBool(specMap, "prune")
	force, _ := yamlutil.GetBool(specMap, "force")
	sync := ir.SyncPolicy{
		Interval:        yamlutil.GetString(specMap, "interval"),
		Timeout:         yamlutil.GetString(specMap, "timeout"),
		Automated:       !suspend,
		Prune:           prune,
		Force:           force,
		SelfHeal:        !suspend,
		ServerSideApply: true,
	}
	if w, set := yamlutil.GetBool(specMap, "wait"); set {
		sync.Wait = &w
	}

	rawPath := strings.TrimSpace(yamlutil.GetString(specMap, "path"))
	gitPath := "."
	if rawPath != "" && path.Clean(rawPath) != "." {
		gitPath = strings.TrimPrefix(path.Clean(rawPath), "./")
	}

	srcRef, _ := yamlutil.GetMap(specMap, "sourceRef")
	refKind := yamlutil.GetString(srcRef, "kind")
	refName := yamlutil.GetString(srcRef, "name")
	refNS := yamlutil.GetString(srcRef, "namespace")
	if refNS == "" {
		refNS = mdNS
	}

	var source ir.ChartSource
	if srcDoc, found := lookupSource(refKind, refNS, refName, byExact, byName); found {
		switch refKind {
		case "OCIRepository":
			source = parseOCIRepository(srcDoc.raw, diags)
			source.GitPath = gitPath
		default: // GitRepository
			srcSpec, _ := yamlutil.GetMap(srcDoc.raw, "spec")
			source = ir.ChartSource{
				Kind:          ir.SourceGit,
				RepoURL:       yamlutil.GetString(srcSpec, "url"),
				GitRef:        extractGitRef(srcSpec),
				GitPath:       gitPath,
				AuthSecretRef: nestedName(srcSpec, "secretRef"),
			}
		}
	} else {
		diags.Add(ir.SeverityWarning, "FLUX_UNRESOLVED_SOURCE_REF", "spec.sourceRef",
			fmt.Sprintf("Could not locate %s %q in namespace %q among input files.", refKind, refName, refNS),
			"Include the GitRepository or OCIRepository YAML alongside the Flux Kustomization.")
		source = ir.ChartSource{
			Kind:    ir.SourceGit,
			GitPath: gitPath,
		}
	}

	kopts := ir.KustomizeOptions{
		NamePrefix: yamlutil.GetString(specMap, "namePrefix"),
		NameSuffix: yamlutil.GetString(specMap, "nameSuffix"),
		Components: yamlutil.GetStringSlice(specMap, "components"),
	}
	if cm, ok := yamlutil.GetMap(specMap, "commonMetadata"); ok {
		kopts.CommonLabels = yamlutil.GetStringMap(cm, "labels")
		kopts.CommonAnnotations = yamlutil.GetStringMap(cm, "annotations")
	}
	for _, rawImg := range yamlutil.GetSlice(specMap, "images") {
		im, ok := rawImg.(map[string]any)
		if !ok {
			continue
		}
		img := ir.KustomizeImage{
			Name:    yamlutil.GetString(im, "name"),
			NewName: yamlutil.GetString(im, "newName"),
			NewTag:  yamlutil.GetString(im, "newTag"),
			Digest:  yamlutil.GetString(im, "digest"),
		}
		if img.Name != "" {
			kopts.Images = append(kopts.Images, img)
		}
	}

	var koptsPtr *ir.KustomizeOptions
	if !kopts.IsEmpty() {
		koptsPtr = &kopts
	}

	var unmapped map[string]any
	for _, field := range []string{"postBuild", "patches", "decryption", "kubeConfig"} {
		if val, exists := specMap[field]; exists && val != nil {
			if unmapped == nil {
				unmapped = map[string]any{}
			}
			unmapped[field] = val
		}
	}
	if len(unmapped) > 0 {
		diags.Add(ir.SeverityLossy, "FLUX_KUSTOMIZATION_UNMAPPED_FIELDS", "spec",
			"Flux Kustomization patches/postBuild/decryption/kubeConfig cannot be automatically translated to all target formats.",
			"Port strategic merge patches or variable substitutions manually in the target platform.")
	}

	return &ir.DeploymentSpec{
		Name:                name,
		WorkloadKind:        ir.WorkloadKustomize,
		TargetNamespace:     targetNS,
		ControllerNamespace: controllerNS,
		Labels:              yamlutil.GetStringMap(md, "labels"),
		Annotations:         yamlutil.GetStringMap(md, "annotations"),
		Source:              source,
		Kustomize:           koptsPtr,
		Sync:                sync,
		DependsOn:           parseFluxDependsOn(specMap),
		SourceFormat:        ir.FormatFlux,
		Unmapped:            unmapped,
	}
}

func sourceKey(kind, ns, name string) string {
	return kind + "/" + ns + "/" + name
}

func lookupSource(kind, ns, name string, byExact, byName map[string]parsedDoc) (parsedDoc, bool) {
	if doc, ok := byExact[sourceKey(kind, ns, name)]; ok {
		return doc, true
	}
	doc, ok := byName[sourceKey(kind, "", name)]
	return doc, ok
}

func parseHelmRelease(hr parsedDoc, byExact, byName map[string]parsedDoc, diags *ir.Diagnostics) *ir.DeploymentSpec {
	if hr.apiVersion != "helm.toolkit.fluxcd.io/v2" {
		diags.Add(ir.SeverityInfo, "FLUX_API_VERSION_UPGRADED", hr.filePath,
			fmt.Sprintf("Normalized %s HelmRelease to canonical IR (Flux output emits helm.toolkit.fluxcd.io/v2).", hr.apiVersion), "")
	}

	md, _ := yamlutil.GetMap(hr.raw, "metadata")
	specMap, _ := yamlutil.GetMap(hr.raw, "spec")

	name := yamlutil.GetString(md, "name")
	if name == "" {
		name = "app"
	}
	mdNS := yamlutil.GetString(md, "namespace")
	if mdNS == "" {
		mdNS = defaultNamespace
	}
	controllerNS := mdNS
	if controllerNS == defaultNamespace {
		controllerNS = ""
	}
	targetNS := yamlutil.GetString(specMap, "targetNamespace")
	if targetNS == "" {
		targetNS = mdNS
	}

	suspend, _ := yamlutil.GetBool(specMap, "suspend")
	sync := ir.SyncPolicy{
		Interval:  yamlutil.GetString(specMap, "interval"),
		Timeout:   yamlutil.GetString(specMap, "timeout"),
		Automated: !suspend,
	}

	parseFluxInstallUpgrade(specMap, &sync)
	ignoreRules := parseFluxDrift(specMap, &sync)

	var source ir.ChartSource
	var valuesFiles []string

	if refMap, ok := yamlutil.GetMap(specMap, "chartRef"); ok {
		refKind := yamlutil.GetString(refMap, "kind")
		refName := yamlutil.GetString(refMap, "name")
		refNS := yamlutil.GetString(refMap, "namespace")
		if refNS == "" {
			refNS = mdNS
		}
		if srcDoc, found := lookupSource(refKind, refNS, refName, byExact, byName); found && refKind == "OCIRepository" {
			source = parseOCIRepository(srcDoc.raw, diags)
		} else {
			diags.Add(ir.SeverityWarning, "FLUX_UNRESOLVED_SOURCE_REF", "spec.chartRef",
				fmt.Sprintf("Could not locate %s %q in namespace %q among input files.", refKind, refName, refNS),
				"Include the OCIRepository YAML file or directory alongside HelmRelease.")
			source = ir.ChartSource{Kind: ir.SourceOCI, Chart: refName}
		}
	} else if chartWrapper, ok := yamlutil.GetMap(specMap, "chart"); ok {
		chartSpec, _ := yamlutil.GetMap(chartWrapper, "spec")
		chartName := yamlutil.GetString(chartSpec, "chart")
		version := yamlutil.GetString(chartSpec, "version")
		valuesFiles = yamlutil.GetStringSlice(chartSpec, "valuesFiles")

		srcRef, _ := yamlutil.GetMap(chartSpec, "sourceRef")
		refKind := yamlutil.GetString(srcRef, "kind")
		refName := yamlutil.GetString(srcRef, "name")
		refNS := yamlutil.GetString(srcRef, "namespace")
		if refNS == "" {
			refNS = mdNS
		}

		srcDoc, found := lookupSource(refKind, refNS, refName, byExact, byName)
		if !found {
			diags.Add(ir.SeverityWarning, "FLUX_UNRESOLVED_SOURCE_REF", "spec.chart.spec.sourceRef",
				fmt.Sprintf("Could not locate %s %q in namespace %q among input files.", refKind, refName, refNS),
				"Include the source repository manifest in the input directory.")
			if refKind == "GitRepository" {
				source = ir.ChartSource{Kind: ir.SourceGit, GitPath: chartName}
			} else {
				source = ir.ChartSource{Kind: ir.SourceHelmRepo, Chart: chartName, Version: version}
			}
		} else {
			srcSpec, _ := yamlutil.GetMap(srcDoc.raw, "spec")
			repoURL := yamlutil.GetString(srcSpec, "url")
			secretName := nestedName(srcSpec, "secretRef")
			insecure, _ := yamlutil.GetBool(srcSpec, "insecure")

			switch refKind {
			case "GitRepository":
				source = ir.ChartSource{
					Kind:            ir.SourceGit,
					RepoURL:         repoURL,
					GitRef:          extractGitRef(srcSpec),
					GitPath:         chartName,
					AuthSecretRef:   secretName,
					InsecureSkipTLS: insecure,
				}
			default: // HelmRepository
				repoType := yamlutil.GetString(srcSpec, "type")
				if repoType == "oci" || strings.HasPrefix(repoURL, "oci://") {
					combined := strings.TrimRight(repoURL, "/") + "/" + strings.TrimLeft(chartName, "/")
					reg, repoPath, parsedChart, err := ir.ParseOCIReference(combined)
					if err != nil {
						diags.Add(ir.SeverityWarning, "FLUX_INVALID_OCI_URL", "spec.url", err.Error(), "")
						source = ir.ChartSource{
							Kind:            ir.SourceOCI,
							Chart:           chartName,
							Version:         version,
							AuthSecretRef:   secretName,
							InsecureSkipTLS: insecure,
						}
					} else {
						source = ir.ChartSource{
							Kind:            ir.SourceOCI,
							Registry:        reg,
							RepositoryPath:  repoPath,
							Chart:           parsedChart,
							Version:         version,
							AuthSecretRef:   secretName,
							InsecureSkipTLS: insecure,
						}
					}
				} else {
					source = ir.ChartSource{
						Kind:            ir.SourceHelmRepo,
						RepoURL:         repoURL,
						Chart:           chartName,
						Version:         version,
						AuthSecretRef:   secretName,
						InsecureSkipTLS: insecure,
					}
				}
			}
		}
	}

	valuesMap, _ := yamlutil.GetMap(specMap, "values")
	valuesFrom := parseFluxValuesFrom(specMap)
	dependsOn := parseFluxDependsOn(specMap)

	var unmapped map[string]any
	if pr := yamlutil.GetSlice(specMap, "postRenderers"); len(pr) > 0 {
		if unmapped == nil {
			unmapped = map[string]any{}
		}
		unmapped["postRenderers"] = pr
		diags.Add(ir.SeverityLossy, "FLUX_POST_RENDERERS_UNMAPPED", "spec.postRenderers",
			"Flux Kustomize postRenderers cannot be automatically translated to other GitOps formats.",
			"Re-implement strategic merge/JSON patches in the target format's Kustomize pipeline.")
	}
	if kc, ok := yamlutil.GetMap(specMap, "kubeConfig"); ok && len(kc) > 0 {
		if unmapped == nil {
			unmapped = map[string]any{}
		}
		unmapped["kubeConfig"] = kc
		diags.Add(ir.SeverityLossy, "FLUX_KUBECONFIG_UNMAPPED", "spec.kubeConfig",
			"Flux remote kubeConfig secret reference was captured in unmapped fields; verify destination cluster configuration in target format.", "")
	}

	return &ir.DeploymentSpec{
		Name:                name,
		ReleaseName:         yamlutil.GetString(specMap, "releaseName"),
		TargetNamespace:     targetNS,
		ControllerNamespace: controllerNS,
		Labels:              yamlutil.GetStringMap(md, "labels"),
		Annotations:         yamlutil.GetStringMap(md, "annotations"),
		Source:              source,
		Values:              valuesMap,
		ValuesFiles:         valuesFiles,
		ValuesFrom:          valuesFrom,
		Sync:                sync,
		DependsOn:           dependsOn,
		IgnoreDifferences:   ignoreRules,
		SourceFormat:        ir.FormatFlux,
		Unmapped:            unmapped,
	}
}

func parseOCIRepository(doc map[string]any, diags *ir.Diagnostics) ir.ChartSource {
	specMap, _ := yamlutil.GetMap(doc, "spec")
	rawURL := yamlutil.GetString(specMap, "url")
	secretName := nestedName(specMap, "secretRef")
	insecure, _ := yamlutil.GetBool(specMap, "insecure")

	version := ""
	if refMap, ok := yamlutil.GetMap(specMap, "ref"); ok {
		switch {
		case yamlutil.GetString(refMap, "digest") != "":
			version = yamlutil.GetString(refMap, "digest")
		case yamlutil.GetString(refMap, "semver") != "":
			version = yamlutil.GetString(refMap, "semver")
		case yamlutil.GetString(refMap, "tag") != "":
			version = yamlutil.GetString(refMap, "tag")
		}
	}

	reg, repoPath, chart, err := ir.ParseOCIReference(rawURL)
	if err != nil {
		diags.Add(ir.SeverityWarning, "FLUX_INVALID_OCI_URL", "spec.url", err.Error(), "")
		return ir.ChartSource{
			Kind:            ir.SourceOCI,
			Version:         version,
			AuthSecretRef:   secretName,
			InsecureSkipTLS: insecure,
		}
	}
	return ir.ChartSource{
		Kind:            ir.SourceOCI,
		Registry:        reg,
		RepositoryPath:  repoPath,
		Chart:           chart,
		Version:         version,
		AuthSecretRef:   secretName,
		InsecureSkipTLS: insecure,
	}
}

func extractGitRef(srcSpec map[string]any) string {
	refMap, ok := yamlutil.GetMap(srcSpec, "ref")
	if !ok {
		return ""
	}
	if tag := yamlutil.GetString(refMap, "tag"); tag != "" {
		return "refs/tags/" + tag
	}
	if branch := yamlutil.GetString(refMap, "branch"); branch != "" {
		return branch
	}
	if commit := yamlutil.GetString(refMap, "commit"); commit != "" {
		return commit
	}
	return yamlutil.GetString(refMap, "name")
}

func nestedName(m map[string]any, key string) string {
	sub, ok := yamlutil.GetMap(m, key)
	if !ok {
		return ""
	}
	return yamlutil.GetString(sub, "name")
}

func parseFluxInstallUpgrade(specMap map[string]any, sync *ir.SyncPolicy) {
	if inst, ok := yamlutil.GetMap(specMap, "install"); ok {
		if b, set := yamlutil.GetBool(inst, "createNamespace"); set && b {
			sync.CreateNamespace = true
		}
		if b, set := yamlutil.GetBool(inst, "serverSideApply"); set && b {
			sync.ServerSideApply = true
		}
		if b, set := yamlutil.GetBool(inst, "skipCRDs"); set && b {
			sync.CRDPolicy = ir.CRDPolicySkip
		}
		if crds := yamlutil.GetString(inst, "crds"); crds != "" {
			sync.CRDPolicy = ir.CRDPolicy(crds)
		}
		if b, set := yamlutil.GetBool(inst, "disableHooks"); set && b {
			sync.DisableHooks = true
		}
		if b, set := yamlutil.GetBool(inst, "disableSchemaValidation"); set && b {
			sync.SkipSchemaValidation = true
		}
		if b, set := yamlutil.GetBool(inst, "disableWait"); set && b {
			w := false
			sync.Wait = &w
		}
		if rem, ok := yamlutil.GetMap(inst, "remediation"); ok {
			if r, set := yamlutil.GetInt(rem, "retries"); set && r > sync.Retries {
				sync.Retries = r
			}
		}
	}

	if upg, ok := yamlutil.GetMap(specMap, "upgrade"); ok {
		if strings.EqualFold(yamlutil.GetString(upg, "serverSideApply"), "enabled") {
			sync.ServerSideApply = true
		}
		if crds := yamlutil.GetString(upg, "crds"); crds != "" {
			sync.CRDPolicy = ir.CRDPolicy(crds)
		}
		if b, set := yamlutil.GetBool(upg, "force"); set && b {
			sync.Force = true
		}
		if b, set := yamlutil.GetBool(upg, "cleanupOnFail"); set && b {
			sync.Atomic = true
		}
		if b, set := yamlutil.GetBool(upg, "disableHooks"); set && b {
			sync.DisableHooks = true
		}
		if b, set := yamlutil.GetBool(upg, "disableSchemaValidation"); set && b {
			sync.SkipSchemaValidation = true
		}
		if b, set := yamlutil.GetBool(upg, "disableWait"); set && b {
			w := false
			sync.Wait = &w
		}
		if rem, ok := yamlutil.GetMap(upg, "remediation"); ok {
			if r, set := yamlutil.GetInt(rem, "retries"); set && r > sync.Retries {
				sync.Retries = r
			}
		}
	}
}

func parseFluxDrift(specMap map[string]any, sync *ir.SyncPolicy) []ir.IgnoreRule {
	dd, ok := yamlutil.GetMap(specMap, "driftDetection")
	if !ok {
		return nil
	}
	if strings.EqualFold(yamlutil.GetString(dd, "mode"), "enabled") {
		sync.SelfHeal = true
		sync.Prune = true
	}
	var rules []ir.IgnoreRule
	for _, rawItem := range yamlutil.GetSlice(dd, "ignore") {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		rule := ir.IgnoreRule{
			JSONPointers: yamlutil.GetStringSlice(item, "paths"),
		}
		if tgt, ok := yamlutil.GetMap(item, "target"); ok {
			rule.Group = yamlutil.GetString(tgt, "group")
			rule.Version = yamlutil.GetString(tgt, "version")
			rule.Kind = yamlutil.GetString(tgt, "kind")
			rule.Name = yamlutil.GetString(tgt, "name")
			rule.Namespace = yamlutil.GetString(tgt, "namespace")
		}
		rules = append(rules, rule)
	}
	return rules
}

func parseFluxValuesFrom(specMap map[string]any) []ir.ValuesFromRef {
	raw := yamlutil.GetSlice(specMap, "valuesFrom")
	if len(raw) == 0 {
		return nil
	}
	var out []ir.ValuesFromRef
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		opt, _ := yamlutil.GetBool(m, "optional")
		out = append(out, ir.ValuesFromRef{
			Kind:       yamlutil.GetString(m, "kind"),
			Name:       yamlutil.GetString(m, "name"),
			ValuesKey:  yamlutil.GetString(m, "valuesKey"),
			TargetPath: yamlutil.GetString(m, "targetPath"),
			Optional:   opt,
		})
	}
	return out
}

func parseFluxDependsOn(specMap map[string]any) []ir.Dependency {
	raw := yamlutil.GetSlice(specMap, "dependsOn")
	if len(raw) == 0 {
		return nil
	}
	var out []ir.Dependency
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		depName := yamlutil.GetString(m, "name")
		if depName == "" {
			continue
		}
		out = append(out, ir.Dependency{
			Name:      depName,
			Namespace: yamlutil.GetString(m, "namespace"),
		})
	}
	return out
}
