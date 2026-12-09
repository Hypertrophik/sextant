package export

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

const maxKustomizationBytes = 10 << 20

// FindParentKustomization looks for kustomization.yaml or kustomization.yml in the parent
// directory of outputDir, returning its path and whether it exists as a regular non-symlink file.
func FindParentKustomization(outputDir string) (string, bool) {
	if strings.TrimSpace(outputDir) == "" {
		return "", false
	}
	absDir, err := filepath.Abs(outputDir)
	if err != nil {
		return "", false
	}
	parent := filepath.Dir(absDir)
	if parent == absDir {
		return "", false
	}
	for _, name := range []string{"kustomization.yaml", "kustomization.yml"} {
		candidate := filepath.Join(parent, name)
		if info, err := os.Lstat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, true
		}
	}
	return "", false
}

// RegisterInParentKustomization appends childDirName to the resources list of parentPath
// while preserving comments and existing formatting via yaml.Node AST editing.
// It confines reads and atomic writes to parentPath's directory via os.OpenRoot, rejecting symlinks
// and replacing hardlinked targets atomically so external files are never written through.
// Returns added=false without writing if childDirName (or ./childDirName) is already listed.
func RegisterInParentKustomization(parentPath, childDirName string) (bool, error) {
	cleanChild := strings.Trim(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(childDirName)), "./"), "/")
	if cleanChild == "" || cleanChild == "." || strings.Contains(cleanChild, "/") {
		return false, fmt.Errorf("invalid child directory name %q", childDirName)
	}
	if strings.TrimSpace(parentPath) == "" {
		return false, fmt.Errorf("parent kustomization path is required")
	}

	absParent, err := filepath.Abs(parentPath)
	if err != nil {
		return false, fmt.Errorf("resolve %s: %w", parentPath, err)
	}
	parentDir := filepath.Dir(absParent)
	baseName := filepath.Base(absParent)

	dirRoot, err := os.OpenRoot(parentDir)
	if err != nil {
		return false, fmt.Errorf("open parent kustomization root %s: %w", parentDir, err)
	}
	defer dirRoot.Close()

	fi, err := dirRoot.Lstat(baseName)
	if err != nil {
		return false, fmt.Errorf("stat %s: %w", parentPath, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("refusing to register through symlink %s", parentPath)
	}
	if !fi.Mode().IsRegular() {
		return false, fmt.Errorf("refusing to register non-regular file %s", parentPath)
	}
	if fi.Size() > maxKustomizationBytes {
		return false, fmt.Errorf("%s exceeds %d byte limit", parentPath, maxKustomizationBytes)
	}

	raw, err := dirRoot.ReadFile(baseName)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", parentPath, err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return false, fmt.Errorf("parse %s: %w", parentPath, err)
	}
	if len(doc.Content) == 0 {
		return false, fmt.Errorf("%s is empty", parentPath)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return false, fmt.Errorf("%s root must be a YAML mapping", parentPath)
	}

	var seqNode *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "resources" {
			seqNode = root.Content[i+1]
			break
		}
	}
	if seqNode == nil {
		keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "resources"}
		seqNode = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		root.Content = append(root.Content, keyNode, seqNode)
	}
	if seqNode.Kind != yaml.SequenceNode {
		return false, fmt.Errorf("%s resources field is not a YAML sequence", parentPath)
	}

	for _, item := range seqNode.Content {
		normalized := strings.Trim(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(item.Value)), "./"), "/")
		if normalized == cleanChild {
			return false, nil
		}
	}

	seqNode.Content = append(seqNode.Content, &yaml.Node{
		Kind:  yaml.ScalarNode,
		Tag:   "!!str",
		Value: cleanChild,
	})

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return false, fmt.Errorf("encode %s: %w", parentPath, err)
	}
	if err := enc.Close(); err != nil {
		return false, fmt.Errorf("close yaml encoder: %w", err)
	}
	if err := writeFile(dirRoot, baseName, buf.Bytes(), true); err != nil {
		return false, fmt.Errorf("write %s: %w", parentPath, err)
	}
	return true, nil
}
