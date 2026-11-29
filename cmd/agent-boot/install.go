package main

// Installing and uninstalling (docs/08-install-update-and-releases.md,
// "Installing"). As in reconcile-checks, the program installs itself: a
// release downloaded and run with no arguments, from anywhere but the folder
// it runs from, copies itself there, writes its config and its systemd user
// unit, and starts. `agent-boot install` does the same on purpose, and is safe
// to run again.
//
// Nothing here needs root, and it refuses to run as root: the service is the
// user's, and so are the sessions it will start (docs/08, "Nothing here needs
// root").

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/jroedel/agent-boot/deploy"
	"github.com/jroedel/agent-boot/foundation/install"
	"github.com/jroedel/agent-boot/foundation/paths"
	"github.com/jroedel/agent-boot/foundation/selfupdate"
	"github.com/jroedel/agent-boot/foundation/systemd"
)

// unitName is the daemon's systemd user unit.
const unitName = "agent-boot.service"

// releaseVersion matches a strict vX.Y.Z: a release build. Only a release
// installs itself on a bare run; a development build prints its usage.
var releaseVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// rootSuggestions are the folders offered as project roots, in order, when
// they exist. The first machine keeps everything in /opt/projects.
var rootSuggestions = []string{"/opt/projects", "~/projects", "~/code", "~/src", "~/work"}

// installOptions are install's flags.
type installOptions struct {
	roots     string // comma-separated; skips the question
	noService bool
}

// shouldSelfInstall reports whether a run with no arguments is a person
// running a downloaded release, which installs itself.
func shouldSelfInstall() bool {
	if !releaseVersion.MatchString(version) {
		return false
	}

	self, err := selfupdate.Self()
	if err != nil {
		return false
	}

	dirs, err := paths.For("agent-boot")
	if err != nil {
		return false
	}

	return filepath.Dir(self) != dirs.Install
}

func installCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent-boot install", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var opt installOptions
	fs.StringVar(&opt.roots, "roots", "", "the project roots, comma-separated, instead of being asked (only used when there is no config yet)")
	fs.BoolVar(&opt.noService, "no-service", false, "install the program and its config, but no systemd unit")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}

		return 2
	}

	if err := runInstall(context.Background(), opt, stdin, stdout); err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	return 0
}

func runInstall(ctx context.Context, opt installOptions, stdin io.Reader, out io.Writer) error {
	if os.Geteuid() == 0 {
		return errors.New("run this as the person who uses Claude Code here, not as root or with sudo: the service is theirs")
	}

	dirs, err := paths.For("agent-boot")
	if err != nil {
		return err
	}

	// 1. The program.
	installed, err := installProgram(ctx, dirs, out)
	if err != nil {
		return err
	}

	// 2. The config, only if there is none: a config a person wrote is theirs.
	configPath := filepath.Join(dirs.Config, "config.toml")
	startable := true

	if _, err := os.Stat(configPath); err == nil {
		say(out, "Keeping the config at %s", configPath)

		if _, err := loadConfig(configPath); err != nil {
			startable = false

			say(out, "It doesn't load: %v", err)
		}
	} else {
		roots := chooseRoots(opt.roots, stdin, out)
		if err := writeConfig(configPath, roots); err != nil {
			return err
		}

		say(out, "Wrote %s", configPath)

		if len(roots) == 0 {
			startable = false

			note(out, "set roots in it (where this machine's projects are), then run: agent-boot install")
		} else {
			note(out, "projects under: %s", strings.Join(roots, ", "))
		}
	}

	// 3. What sessions will need.
	for _, tool := range []string{"tmux", "claude"} {
		if _, err := exec.LookPath(tool); err != nil {
			note(out, "%s is not installed (or not on PATH); agent-boot can't start sessions without it", tool)
		}
	}

	// 4. The service.
	if opt.noService {
		say(out, "Done; no service installed (--no-service).")
		return nil
	}

	if err := systemd.Available(ctx); err != nil {
		note(out, "%v, so no service was installed. Start it by hand: %s daemon", err, installed)
		return nil
	}

	if err := installUnit(ctx, dirs, installed, startable, out); err != nil {
		return err
	}

	ensureLinger(ctx, out)

	say(out, "Done. Logs: journalctl --user -u agent-boot -f")

	return nil
}

// installProgram copies this binary into the install folder, unless it is
// already running from there or the copy there is newer. It returns the
// installed path.
func installProgram(ctx context.Context, dirs paths.Dirs, out io.Writer) (string, error) {
	target := filepath.Join(dirs.Install, "agent-boot")

	self, err := selfupdate.Self()
	if err != nil {
		return "", err
	}

	if self == target {
		say(out, "agent-boot %s is installed at %s", version, target)
		return target, nil
	}

	if there := installedVersion(ctx, target); there != "" && selfupdate.Newer(version, there) {
		say(out, "Keeping the newer agent-boot %s at %s (this is %s)", there, target, version)
		return target, nil
	}

	if _, err := install.Copy(self, dirs.Install, "agent-boot"); err != nil {
		return "", err
	}

	say(out, "Installed agent-boot %s at %s", version, target)

	if !onPath(dirs.Install) {
		note(out, "%s is not on your PATH", dirs.Install)
	}

	return target, nil
}

// installedVersion is what the program at path says its version is, or "".
func installedVersion(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	b, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return ""
	}

	if f := strings.Fields(string(b)); len(f) > 1 {
		return f[1]
	}

	return ""
}

// chooseRoots decides the project roots for a new config: from --roots, or by
// asking at a terminal, or from the suggestions that exist. It may be empty,
// and then the config is written without roots and the service isn't started.
func chooseRoots(flagRoots string, stdin io.Reader, out io.Writer) []string {
	if flagRoots != "" {
		return splitRoots(flagRoots)
	}

	found := existingSuggestions()

	if !isTerminal(stdin) {
		return found
	}

	fmt.Fprintf(out, "Where are this machine's projects? Folders, comma-separated [%s]: ", strings.Join(found, ", "))

	line, _ := bufio.NewReader(stdin).ReadString('\n')
	if line = strings.TrimSpace(line); line != "" {
		return splitRoots(line)
	}

	return found
}

func splitRoots(s string) []string {
	var roots []string

	for r := range strings.SplitSeq(s, ",") {
		if r = strings.TrimSpace(r); r != "" {
			roots = append(roots, r)
		}
	}

	return roots
}

// existingSuggestions are the suggested roots that exist on this machine.
func existingSuggestions() []string {
	home, _ := os.UserHomeDir()

	var found []string

	for _, s := range rootSuggestions {
		path := s
		if rest, ok := strings.CutPrefix(s, "~/"); ok {
			path = filepath.Join(home, rest)
		}

		if info, err := os.Stat(path); err == nil && info.IsDir() {
			found = append(found, s)
		}
	}

	return found
}

// rootsLine and nameLine are the example config's lines that a new config
// fills in.
var (
	rootsLine = regexp.MustCompile(`(?m)^roots\s*=.*$`)
	nameLine  = regexp.MustCompile(`(?m)^machine_name\s*=\s*"[^"]*"`)
)

// newConfig is the example config with this machine's name and roots.
func newConfig(machine string, roots []string) string {
	quoted := make([]string, len(roots))
	for i, r := range roots {
		quoted[i] = strconv.Quote(r)
	}

	cfg := rootsLine.ReplaceAllLiteralString(deploy.ExampleConfig,
		"roots     = ["+strings.Join(quoted, ", ")+"]          # where this machine's projects are")

	if machine != "" {
		cfg = nameLine.ReplaceAllLiteralString(cfg, "machine_name = "+strconv.Quote(machine))
	}

	return cfg
}

func writeConfig(path string, roots []string) error {
	machine, _ := os.Hostname()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("making %s: %w", filepath.Dir(path), err)
	}

	return os.WriteFile(path, []byte(newConfig(machine, roots)), 0o600)
}

// unitFor is the shipped unit, pointed at the installed program.
func unitFor(installed string) string {
	return regexp.MustCompile(`(?m)^ExecStart=.*$`).ReplaceAllLiteralString(deploy.Unit, "ExecStart="+installed+" daemon")
}

func unitPath() (string, error) {
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}

		config = filepath.Join(home, ".config")
	}

	return filepath.Join(config, "systemd", "user", unitName), nil
}

// installUnit writes the unit, enables it, and (re)starts it when the config
// can be started with.
func installUnit(ctx context.Context, dirs paths.Dirs, installed string, startable bool, out io.Writer) error {
	path, err := unitPath()
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	if err := os.WriteFile(path, []byte(unitFor(installed)), 0o644); err != nil {
		return fmt.Errorf("writing the service: %w", err)
	}

	for _, args := range [][]string{{"daemon-reload"}, {"enable", unitName}} {
		if _, err := systemd.User(ctx, args...); err != nil {
			return err
		}
	}

	if !startable {
		say(out, "Installed the service, not started: the config needs roots first")
		return nil
	}

	if _, err := systemd.User(ctx, "restart", unitName); err != nil {
		return err
	}

	say(out, "Started the agent-boot user service")

	return nil
}

// ensureLinger keeps the service running when nobody is logged in, or says
// what an administrator has to run.
func ensureLinger(ctx context.Context, out io.Writer) {
	u, err := user.Current()
	if err != nil {
		return
	}

	if on, err := systemd.Linger(ctx, u.Username); err == nil && on {
		return
	}

	if err := systemd.EnableLinger(ctx, u.Username); err != nil {
		note(out, "couldn't keep agent-boot running while nobody is logged in (%v).", err)
		note(out, "An administrator can, once: sudo loginctl enable-linger %s", u.Username)

		return
	}

	note(out, "it keeps running when nobody is logged in (lingering is on)")
}

// uninstallCommand removes the service and the program. It never touches the
// config or the state, and says where they are.
func uninstallCommand(stdout, stderr io.Writer) int {
	ctx := context.Background()

	dirs, err := paths.For("agent-boot")
	if err != nil {
		fmt.Fprintln(stderr, "agent-boot:", err)
		return 1
	}

	if path, err := unitPath(); err == nil {
		if _, statErr := os.Stat(path); statErr == nil {
			if systemd.Available(ctx) == nil {
				_, _ = systemd.User(ctx, "disable", "--now", unitName)
			}

			if err := os.Remove(path); err != nil {
				fmt.Fprintln(stderr, "agent-boot:", err)
				return 1
			}

			if systemd.Available(ctx) == nil {
				_, _ = systemd.User(ctx, "daemon-reload")
			}

			say(stdout, "Stopped and removed the service")
		}
	}

	target := filepath.Join(dirs.Install, "agent-boot")
	for _, suffix := range []string{"", ".old", ".new", ".probation", ".refused"} {
		_ = os.Remove(target + suffix)
	}

	say(stdout, "Removed %s", target)
	note(stdout, "kept the config in %s and the state in %s; remove them by hand if you want them gone", dirs.Config, dirs.Data)
	note(stdout, "revoking this machine is done on eumaeus")

	return 0
}

func say(w io.Writer, format string, a ...any)  { fmt.Fprintf(w, "==> "+format+"\n", a...) }
func note(w io.Writer, format string, a ...any) { fmt.Fprintf(w, "    "+format+"\n", a...) }

func onPath(dir string) bool {
	for p := range strings.SplitSeq(os.Getenv("PATH"), string(os.PathListSeparator)) {
		if p == dir {
			return true
		}
	}

	return false
}

// isTerminal reports whether r is a terminal a person can answer at.
//
// By asking for its terminal settings (TCGETS), which only a terminal has.
// "Is it a character device?" is not enough: /dev/null is one, and an
// installer run with </dev/null asked a question nobody could answer.
func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}

	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&t)))

	return errno == 0
}
