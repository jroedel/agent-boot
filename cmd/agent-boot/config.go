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
	"strconv"
	"strings"
	"time"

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

// eumaeusConfig switches the eumaeus client on. Off by default: a machine
// talks to eumaeus once a person has enrolled it and said so (docs/05).
type eumaeusConfig struct {
	Enabled bool `toml:"enabled"`
}

type driversConfig struct {
	ClaudeCode claudeCodeConfig `toml:"claude-code"`
}

// claudeCodeConfig is the Claude Code driver's settings (docs/04).
type claudeCodeConfig struct {
	Enabled                *bool    `toml:"enabled"` // on unless set false
	AllowedPermissionModes []string `toml:"allowed_permission_modes"`
	DefaultPermissionMode  string   `toml:"default_permission_mode"`
	ResumableMaxAge        string   `toml:"resumable_max_age"`
	SendTitles             *bool    `toml:"send_titles"`
	AllowTrustFromPhone    *bool    `toml:"allow_trust_from_phone"`
	AllowOpeningPrompt     *bool    `toml:"allow_opening_prompt"`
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
	if !slices.Contains(c.allowedModes(), c.defaultMode()) {
		return fmt.Errorf("default_permission_mode %q is not in allowed_permission_modes", c.defaultMode())
	}

	if _, err := parseAge(cc.ResumableMaxAge); err != nil {
		return fmt.Errorf("resumable_max_age: %w", err)
	}

	if c.Dev.Prefix != "" && !validPrefix(c.Dev.Prefix) {
		return fmt.Errorf("dev.prefix %q may hold only lower-case letters, digits and -", c.Dev.Prefix)
	}

	return c.checkEumaeus()
}

// defaultResumableMaxAge is how old a resumable session may be and still be
// listed, or resumed through agent-boot, when the config doesn't say
// (docs/03). Two weeks: people discuss sensitive things with agents, and an
// old session's title, and the ability to reopen it from a phone, shouldn't
// outlive the work. Running sessions are always listed.
const defaultResumableMaxAge = 14 * 24 * time.Hour

// parseAge reads an age such as "14d", "12h" or "90m". Go's durations have no
// days, and days are what a person means here. Empty is the default.
func parseAge(s string) (time.Duration, error) {
	if s == "" {
		return defaultResumableMaxAge, nil
	}

	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("%q is not a number of days, like \"14d\"", s)
		}

		return time.Duration(n) * 24 * time.Hour, nil
	}

	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q is not an age, like \"14d\" or \"12h\"", s)
	}

	return d, nil
}

// The permission modes a machine allows when its config doesn't say, and the
// one used when a request names none (docs/04, "Permission modes"): none of
// them lets the agent act without asking first.
var (
	defaultAllowedModes = []string{"manual", "acceptEdits", "plan"}
	defaultDefaultMode  = "manual"
)

// allowedModes are the permission modes a request may ask for.
func (c config) allowedModes() []string {
	if m := c.Drivers.ClaudeCode.AllowedPermissionModes; len(m) > 0 {
		return m
	}

	return defaultAllowedModes
}

// defaultMode is the permission mode used when a request names none.
func (c config) defaultMode() string {
	if m := c.Drivers.ClaudeCode.DefaultPermissionMode; m != "" {
		return m
	}

	return defaultDefaultMode
}

// allowTrustFromPhone is whether the phone may say "I trust this folder": it
// may unless the config says otherwise (docs/04, "Folder trust").
func (c config) allowTrustFromPhone() bool {
	return c.Drivers.ClaudeCode.AllowTrustFromPhone == nil || *c.Drivers.ClaudeCode.AllowTrustFromPhone
}

// allowOpeningPrompt is whether a request from the phone may carry an
// opening prompt: it may unless the config says otherwise (docs/07).
func (c config) allowOpeningPrompt() bool {
	return c.Drivers.ClaudeCode.AllowOpeningPrompt == nil || *c.Drivers.ClaudeCode.AllowOpeningPrompt
}

// prefix names the tmux socket and the units (docs/02, "Configuration").
func (c config) prefix() string {
	if c.Dev.Prefix != "" {
		return c.Dev.Prefix
	}

	return "agent-boot"
}

// claudeEnabled is whether the Claude Code driver is on: it is unless the
// config says otherwise.
func (c config) claudeEnabled() bool {
	return c.Drivers.ClaudeCode.Enabled == nil || *c.Drivers.ClaudeCode.Enabled
}

// sendTitles is whether session titles are reported: they are unless the
// config says otherwise.
func (c config) sendTitles() bool {
	return c.Drivers.ClaudeCode.SendTitles == nil || *c.Drivers.ClaudeCode.SendTitles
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
