package main

// The config file (docs/02-architecture.md, "Configuration"). Every key the
// docs describe is declared here, even the ones a later milestone will use,
// because the file is decoded strictly: an unknown key stops the program at
// start, so a misspelled `roots` never quietly searches nothing. Neither
// sibling project decodes strictly; that is the one deliberate departure.

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// config is config.toml. It holds no secret: the machine token is a file of
// its own (docs/07-security.md, "Secrets on the machine").
type config struct {
	MachineName string   `toml:"machine_name"`
	EumaeusURL  string   `toml:"eumaeus_url"`
	LogLevel    string   `toml:"log_level"`
	Roots       []string `toml:"roots"`
	MaxDepth    int      `toml:"max_depth"`
	Exclude     []string `toml:"exclude"`
	Include     []string `toml:"include"`

	Eumaeus    eumaeusConfig    `toml:"eumaeus"`
	Drivers    driversConfig    `toml:"drivers"`
	Companions companionsConfig `toml:"companions"`
	Desk       deskConfig       `toml:"desk"`
	Dev        devConfig        `toml:"dev"`
}

// eumaeusConfig switches the eumaeus client on. Off until eumaeus serves its
// side (docs/05); the client is built against a fake in the meantime.
type eumaeusConfig struct {
	Enabled bool `toml:"enabled"`
}

type driversConfig struct {
	ClaudeCode claudeCodeConfig `toml:"claude-code"`
}

// claudeCodeConfig is the Claude Code driver's settings (docs/04).
type claudeCodeConfig struct {
	Enabled                bool     `toml:"enabled"`
	AllowedPermissionModes []string `toml:"allowed_permission_modes"`
	DefaultPermissionMode  string   `toml:"default_permission_mode"`
	ResumableMaxAge        string   `toml:"resumable_max_age"`
	SendTitles             *bool    `toml:"send_titles"`
	AllowTrustFromPhone    *bool    `toml:"allow_trust_from_phone"`
}

type companionsConfig struct {
	Browser browserConfig `toml:"browser"`
}

// browserConfig is the browser companion's settings (docs/04, "Companions").
type browserConfig struct {
	Enabled        bool     `toml:"enabled"`
	BrowserCommand []string `toml:"browser_command"`
}

// deskConfig is what happens on the machine's own screen (docs/04, "Seeing
// it at the desk").
type deskConfig struct {
	PopupOnLaunch   *bool    `toml:"popup_on_launch"`
	AutostartAttach bool     `toml:"autostart_attach"`
	DeskTerminal    []string `toml:"desk_terminal"`
}

// devConfig keeps a development copy away from the real install's sessions:
// its own tmux socket and its own unit-name prefix (docs/02). A real install
// leaves it out.
type devConfig struct {
	Prefix string `toml:"prefix"`
}

// logLevels are the levels log_level accepts.
var logLevels = map[string]slog.Level{
	"":      slog.LevelInfo,
	"debug": slog.LevelDebug,
	"info":  slog.LevelInfo,
	"warn":  slog.LevelWarn,
	"error": slog.LevelError,
}

// loadConfig reads and checks the config at path.
func loadConfig(path string) (config, error) {
	var cfg config

	md, err := toml.DecodeFile(path, &cfg)
	if errors.Is(err, os.ErrNotExist) {
		return config{}, fmt.Errorf("there is no config at %s: copy config.example.toml there and set roots", path)
	}

	if err != nil {
		return config{}, fmt.Errorf("reading %s: %w", path, err)
	}

	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			keys = append(keys, k.String())
		}

		return config{}, fmt.Errorf("%s has settings this version doesn't know: %s (misspelled, or from a newer version?)",
			path, strings.Join(keys, ", "))
	}

	return cfg, cfg.check()
}

// check refuses a config that would make the program do something other than
// what the person meant.
func (c config) check() error {
	if _, ok := logLevels[c.LogLevel]; !ok {
		return fmt.Errorf("log_level %q is not one of debug, info, warn, error", c.LogLevel)
	}

	if len(c.Roots) == 0 {
		return errors.New("roots is empty: say where this machine's projects are, for example roots = [\"/opt/projects\"]")
	}

	for _, r := range c.Roots {
		if !filepath.IsAbs(r) && !strings.HasPrefix(r, "~/") {
			return fmt.Errorf("root %q is not an absolute path", r)
		}
	}

	if c.MaxDepth < 0 {
		return fmt.Errorf("max_depth %d is negative", c.MaxDepth)
	}

	cc := c.Drivers.ClaudeCode
	if cc.DefaultPermissionMode != "" && !slices.Contains(cc.AllowedPermissionModes, cc.DefaultPermissionMode) {
		return fmt.Errorf("default_permission_mode %q is not in allowed_permission_modes", cc.DefaultPermissionMode)
	}

	if c.Dev.Prefix != "" && !validPrefix(c.Dev.Prefix) {
		return fmt.Errorf("dev.prefix %q may hold only lower-case letters, digits and -", c.Dev.Prefix)
	}

	return nil
}

// level is the configured log level.
func (c config) level() slog.Level { return logLevels[c.LogLevel] }

func validPrefix(s string) bool {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}

	return true
}
