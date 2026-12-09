package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"sextant/internal/config"
)

func TestLoadDefaultsSaveAndSetField(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "nested", "config.yaml")

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load missing config error: %v", err)
	}
	if cfg.DefaultFormat != "flux" || cfg.DefaultPreset != "production" || cfg.FleetDefaultTarget != "all" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	if err := config.SetField(cfg, "defaultFormat", "argocd"); err != nil {
		t.Fatalf("SetField defaultFormat error: %v", err)
	}
	if err := config.SetField(cfg, "argoProject", "platform"); err != nil {
		t.Fatalf("SetField argoProject error: %v", err)
	}
	if err := config.SetField(cfg, "ingressClassName", "nginx"); err != nil {
		t.Fatalf("SetField ingressClassName error: %v", err)
	}
	if err := config.SetField(cfg, "includeKustomization", "true"); err != nil {
		t.Fatalf("SetField includeKustomization error: %v", err)
	}
	if err := config.SetField(cfg, "unknownKey", "x"); err == nil {
		t.Fatalf("expected error for unknown config key")
	}

	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save error: %v", err)
	}

	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Reload error: %v", err)
	}
	if reloaded.DefaultFormat != "argocd" || reloaded.ArgoProject != "platform" ||
		reloaded.IngressClassName != "nginx" || !reloaded.IncludeKustomization {
		t.Fatalf("reloaded config mismatch: %+v", reloaded)
	}
}

func TestConfigRejectsSymlinkAndUsesPrivatePerms(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.yaml")
	if err := os.WriteFile(secret, []byte("defaultFormat: argocd\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.yaml")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(link); err == nil {
		t.Fatalf("expected Load to reject symlink")
	}
	if err := config.Save(link, config.Defaults()); err == nil {
		t.Fatalf("expected Save to reject symlink")
	}

	realCfg := filepath.Join(dir, "sub", "config.yaml")
	if err := config.Save(realCfg, config.Defaults()); err != nil {
		t.Fatalf("Save error: %v", err)
	}
	info, err := os.Stat(realCfg)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("expected 0600 permissions on config file, got %o", info.Mode().Perm())
	}
}
