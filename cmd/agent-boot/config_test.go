package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func configFile(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

// The example is what the installer copies, so it must always load as it is.
func TestTheExampleConfigLoads(t *testing.T) {
	cfg, err := loadConfig("../../deploy/config.example.toml")
	if err != nil {
		t.Fatalf("the example config doesn't load: %v", err)
	}

	if len(cfg.Roots) == 0 || cfg.MachineName == "" {
		t.Errorf("the example lost its roots or machine_name: %+v", cfg)
	}
}

func TestAnUnknownKeyStopsTheProgram(t *testing.T) {
	_, err := loadConfig(configFile(t, "roots = [\"/opt/projects\"]\nrots = [\"/x\"]\n"))
	if err == nil || !strings.Contains(err.Error(), "rots") {
		t.Fatalf("err = %v, want one naming the unknown key", err)
	}
}

func TestAnUnknownKeyInATableStopsTheProgram(t *testing.T) {
	_, err := loadConfig(configFile(t, "roots = [\"/opt/projects\"]\n[drivers.claude-code]\nenabld = true\n"))
	if err == nil || !strings.Contains(err.Error(), "enabld") {
		t.Fatalf("err = %v, want one naming the unknown key", err)
	}
}

func TestRootsAreRequired(t *testing.T) {
	if _, err := loadConfig(configFile(t, "max_depth = 2\n")); err == nil {
		t.Fatal("a config without roots loaded")
	}
}

func TestARelativeRootIsRefused(t *testing.T) {
	if _, err := loadConfig(configFile(t, "roots = [\"projects\"]\n")); err == nil {
		t.Fatal("a relative root was accepted")
	}
}

func TestTheDefaultModeMustBeAllowed(t *testing.T) {
	body := "roots = [\"/opt/projects\"]\n[drivers.claude-code]\nallowed_permission_modes = [\"plan\"]\ndefault_permission_mode = \"acceptEdits\"\n"
	if _, err := loadConfig(configFile(t, body)); err == nil {
		t.Fatal("a default mode outside the allowed list was accepted")
	}
}

func TestAMissingConfigSaysWhatToDo(t *testing.T) {
	_, err := loadConfig(filepath.Join(t.TempDir(), "config.toml"))
	if err == nil || !strings.Contains(err.Error(), "config.example.toml") {
		t.Fatalf("err = %v, want one that says where the example is", err)
	}
}

func TestADevConfigKeepsItsStateBesideIt(t *testing.T) {
	dir := t.TempDir()

	d, err := resolveDirs(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}

	if d.Config != dir || d.Data != filepath.Join(dir, "state") {
		t.Errorf("got %+v", d)
	}
}

func TestAgesAreReadWithDays(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 14 * 24 * time.Hour, "30d": 30 * 24 * time.Hour, "7d": 7 * 24 * time.Hour, "12h": 12 * time.Hour, "90m": 90 * time.Minute} {
		if got, err := parseAge(in); err != nil || got != want {
			t.Errorf("parseAge(%q) = %v, %v; want %v", in, got, err, want)
		}
	}

	for _, bad := range []string{"30", "d", "-1d", "0d", "soon"} {
		if _, err := parseAge(bad); err == nil {
			t.Errorf("parseAge(%q) accepted", bad)
		}
	}
}

func TestAConfigThatSaysNothingAllowsOnlyModesThatAsk(t *testing.T) {
	cfg, err := loadConfig(configFile(t, "roots = [\"/opt/projects\"]\n"))
	if err != nil {
		t.Fatal(err)
	}

	if got := strings.Join(cfg.allowedModes(), ","); got != "manual,acceptEdits,plan" || cfg.defaultMode() != "manual" {
		t.Errorf("modes = %s, default %s", got, cfg.defaultMode())
	}

	if !cfg.allowTrustFromPhone() || cfg.prefix() != "agent-boot" {
		t.Errorf("trust from phone %v, prefix %s", cfg.allowTrustFromPhone(), cfg.prefix())
	}
}

func TestADevelopmentPrefixKeepsAwayFromTheRealInstall(t *testing.T) {
	cfg, err := loadConfig(configFile(t, "roots = [\"/opt/projects\"]\n[dev]\nprefix = \"abdev\"\n"))
	if err != nil {
		t.Fatal(err)
	}

	if cfg.prefix() != "abdev" {
		t.Errorf("prefix = %s", cfg.prefix())
	}
}
