package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"sextant/internal/formats"
	"sextant/internal/formats/yamlutil"
)

const maxConfigBytes = 1 << 20 // 1 MiB

// Config persists workspace-level GitOps preferences to reduce repetitive inputs.
type Config struct {
	DefaultFormat         string `yaml:"defaultFormat,omitempty" json:"defaultFormat,omitempty"`
	DefaultPreset         string `yaml:"defaultPreset,omitempty" json:"defaultPreset,omitempty"`
	DefaultInterval       string `yaml:"defaultInterval,omitempty" json:"defaultInterval,omitempty"`
	DefaultOutputBase     string `yaml:"defaultOutputBase,omitempty" json:"defaultOutputBase,omitempty"`
	IncludeKustomization  bool   `yaml:"includeKustomization,omitempty" json:"includeKustomization,omitempty"`
	IncludeNamespace      bool   `yaml:"includeNamespace,omitempty" json:"includeNamespace,omitempty"`
	FluxGitSourceName     string `yaml:"fluxGitSourceName,omitempty" json:"fluxGitSourceName,omitempty"`
	ArgoProject           string `yaml:"argoProject,omitempty" json:"argoProject,omitempty"`
	ArgoDestination       string `yaml:"argoDestination,omitempty" json:"argoDestination,omitempty"`
	ArgoIncludeRepoSecret bool   `yaml:"argoIncludeRepoSecret,omitempty" json:"argoIncludeRepoSecret,omitempty"`
	FleetDefaultTarget    string `yaml:"fleetDefaultTarget,omitempty" json:"fleetDefaultTarget,omitempty"`
	FleetGitRepoURL       string `yaml:"fleetGitRepoUrl,omitempty" json:"fleetGitRepoUrl,omitempty"`
	FleetGitBranch        string `yaml:"fleetGitBranch,omitempty" json:"fleetGitBranch,omitempty"`
	IngressClassName      string `yaml:"ingressClassName,omitempty" json:"ingressClassName,omitempty"`
	StorageClassName      string `yaml:"storageClassName,omitempty" json:"storageClassName,omitempty"`
}

// Defaults returns standard workspace defaults for Sextant.
func Defaults() *Config {
	return &Config{
		DefaultFormat:      "flux",
		DefaultPreset:      "production",
		DefaultInterval:    "10m",
		DefaultOutputBase:  "./deploy",
		FluxGitSourceName:  "flux-system",
		ArgoProject:        "default",
		ArgoDestination:    "https://kubernetes.default.svc",
		FleetDefaultTarget: "all",
		FleetGitBranch:     "main",
	}
}

// DefaultPath returns the standard user configuration path (~/.config/sextant/config.yaml).
func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "sextant", "config.yaml")
}

// Load reads configuration from path (or DefaultPath if empty), falling back to Defaults when absent.
func Load(path string) (*Config, error) {
	if path == "" {
		path = DefaultPath()
	}
	cfg := Defaults()
	if path == "" {
		return cfg, nil
	}

	dir := filepath.Dir(path)
	base := filepath.Base(path)
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return nil, fmt.Errorf("open config dir %s: %w", dir, err)
	}
	defer root.Close()

	info, err := root.Lstat(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return nil, fmt.Errorf("stat config %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing to read non-regular config file %s", path)
	}
	f, err := root.Open(base)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	if len(raw) > maxConfigBytes {
		return nil, fmt.Errorf("config %s exceeds %d byte limit", path, maxConfigBytes)
	}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg, nil
}

// Save writes cfg to path (or DefaultPath if empty), creating parent directories as needed.
func Save(path string, cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("config is nil")
	}
	if path == "" {
		path = DefaultPath()
	}
	if path == "" {
		return fmt.Errorf("unable to determine user config directory")
	}
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	out, err := yamlutil.MarshalDocument(cfg)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open config dir %s: %w", dir, err)
	}
	defer root.Close()
	if info, statErr := root.Lstat(base); statErr == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to overwrite non-regular config file %s", path)
	}
	tmpName := fmt.Sprintf(".%s.tmp-%d", base, os.Getpid())
	for i := 0; i < 32; i++ {
		cand := tmpName
		if i > 0 {
			cand = fmt.Sprintf("%s-%d", tmpName, i)
		}
		tf, openErr := root.OpenFile(cand, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if openErr != nil {
			if errors.Is(openErr, os.ErrExist) {
				continue
			}
			return fmt.Errorf("create temp config %s: %w", path, openErr)
		}
		_, writeErr := tf.Write([]byte(out))
		closeErr := tf.Close()
		if writeErr != nil {
			_ = root.Remove(cand)
			return fmt.Errorf("write config %s: %w", path, writeErr)
		}
		if closeErr != nil {
			_ = root.Remove(cand)
			return fmt.Errorf("close config %s: %w", path, closeErr)
		}
		if err := root.Rename(cand, base); err != nil {
			_ = root.Remove(cand)
			return fmt.Errorf("replace config %s: %w", path, err)
		}
		return nil
	}
	return fmt.Errorf("unable to allocate temp file for config %s", path)
}

// SetField updates a named configuration field from a string CLI value.
func SetField(cfg *Config, key, value string) error {
	if cfg == nil {
		return fmt.Errorf("config is nil")
	}
	v := strings.TrimSpace(value)
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "defaultformat":
		f, err := formats.ParseFormat(v)
		if err != nil {
			return err
		}
		cfg.DefaultFormat = string(f)
	case "defaultpreset":
		p := strings.ToLower(v)
		if p != "production" && p != "minimal" {
			return fmt.Errorf("invalid defaultPreset %q (expected production or minimal)", value)
		}
		cfg.DefaultPreset = p
	case "defaultinterval":
		if _, err := yamlutil.ParseDurationSeconds(v); err != nil || v == "" {
			return fmt.Errorf("invalid defaultInterval %q", value)
		}
		cfg.DefaultInterval = v
	case "defaultoutputbase":
		if v == "" {
			return fmt.Errorf("defaultOutputBase cannot be empty")
		}
		cfg.DefaultOutputBase = v
	case "includekustomization":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("invalid boolean for includeKustomization: %w", err)
		}
		cfg.IncludeKustomization = b
	case "includenamespace":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("invalid boolean for includeNamespace: %w", err)
		}
		cfg.IncludeNamespace = b
	case "fluxgitsourcename":
		cfg.FluxGitSourceName = v
	case "argoproject":
		cfg.ArgoProject = v
	case "argodestination":
		cfg.ArgoDestination = v
	case "argoincludereposecret":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("invalid boolean for argoIncludeRepoSecret: %w", err)
		}
		cfg.ArgoIncludeRepoSecret = b
	case "fleetdefaulttarget":
		cfg.FleetDefaultTarget = v
	case "fleetgitrepourl":
		cfg.FleetGitRepoURL = v
	case "fleetgitbranch":
		cfg.FleetGitBranch = v
	case "ingressclassname":
		cfg.IngressClassName = v
	case "storageclassname":
		cfg.StorageClassName = v
	default:
		return fmt.Errorf("unknown config key %q", key)
	}
	return nil
}
