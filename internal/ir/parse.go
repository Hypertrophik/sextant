package ir

// InputFile represents one raw YAML manifest loaded from a file or directory for parsing.
type InputFile struct {
	Path    string
	Content []byte
}

// ParseResult bundles canonical DeploymentSpecs parsed from input manifests alongside diagnostics.
type ParseResult struct {
	SourceFormat Format
	Specs        []*DeploymentSpec
	Diagnostics  Diagnostics
}
