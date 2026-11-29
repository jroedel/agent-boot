package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A new config is the example with this machine's name and roots, and it
// must load as it is written.
func TestANewConfigLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")

	if err := os.WriteFile(path, []byte(newConfig("laptop", []string{"/opt/projects", "~/code"})), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatalf("the new config doesn't load: %v", err)
	}

	if cfg.MachineName != "laptop" {
		t.Errorf("machine_name = %q", cfg.MachineName)
	}

	if strings.Join(cfg.Roots, ",") != "/opt/projects,~/code" {
		t.Errorf("roots = %v", cfg.Roots)
	}
}

// A config written with no roots is written anyway, for a person to finish;
// it must not load, so that the service isn't started on it.
func TestANewConfigWithoutRootsDoesNotLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")

	if err := os.WriteFile(path, []byte(newConfig("laptop", nil)), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := loadConfig(path); err == nil {
		t.Fatal("a config with no roots loaded")
	}
}

func TestTheUnitStartsTheInstalledProgram(t *testing.T) {
	unit := unitFor("/home/someone/.local/bin/agent-boot")

	if !strings.Contains(unit, "\nExecStart=/home/someone/.local/bin/agent-boot daemon\n") {
		t.Errorf("unit:\n%s", unit)
	}

	if strings.Count(unit, "ExecStart=") != 1 {
		t.Error("more than one ExecStart")
	}
}

func TestOnlyAReleaseInstallsItselfOnABareRun(t *testing.T) {
	for v, want := range map[string]bool{"v0.0.1": true, "v1.2.3": true, "dev": false, "v0.0.1-3-gabc": false, "abc1234-dirty": false} {
		if got := releaseVersion.MatchString(v); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}

func TestRootsFromTheFlagAreSplitAndTrimmed(t *testing.T) {
	if got := strings.Join(splitRoots(" /opt/projects , ~/code,,"), "|"); got != "/opt/projects|~/code" {
		t.Errorf("got %q", got)
	}
}

// /dev/null is a character device but not a terminal: an installer run with
// </dev/null must not ask a question.
func TestDevNullIsNotATerminal(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if isTerminal(f) {
		t.Error("/dev/null was taken for a terminal")
	}
}
