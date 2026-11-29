// Command agent-boot brings coding agents online on this machine, on request,
// and keeps eumaeus told what is here (docs/01-overview.md).
//
// systemd runs `agent-boot daemon`; the rest of the command line is for a
// person at the machine and for development (docs/02-architecture.md,
// "Commands"):
//
//	agent-boot                            a downloaded release, run: installs itself
//	agent-boot install [--roots <dirs>]   install (or reinstall) the program, its config and its service
//	agent-boot uninstall                  remove the service and the program; never the config or state
//	agent-boot inventory [--config <path>] what would be reported, as JSON, without sending it
//	agent-boot daemon [--config <path>]   the service
//	agent-boot launch <folder> [--name --mode --trust]  start a session in a listed folder
//	agent-boot resume <session-id> [--name --mode --trust]  continue a session
//	agent-boot stop <session-id or name>  stop a session agent-boot started
//	agent-boot attach [name]              show the sessions' terminals here
//	agent-boot version                    version, system, Go, and the update key's fingerprint
//	agent-boot update [--check|--forget]  install a newer release now, or only say whether there is one
//
// The other commands in docs/02 arrive with the milestones that need them.
package main

import (
	"fmt"
	"io"
	"os"
	"runtime"
)

// version is stamped by the build: -ldflags "-X main.version=vX.Y.Z". A build
// without it is "dev", and a build from a checkout is whatever `git describe`
// says; neither is a strict vX.Y.Z, so neither ever updates itself.
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	// Answered before anything else, with no side effects: the updater runs a
	// downloaded release as `version` to smoke-test it, and the release
	// workflow reads the key's fingerprint from it.
	if len(args) > 0 && args[0] == "version" {
		fmt.Fprintf(stdout, "agent-boot %s %s/%s %s %s\n", version, runtime.GOOS, runtime.GOARCH, runtime.Version(), keyWord())
		return 0
	}

	if len(args) == 0 {
		// A downloaded release, run as it is, installs itself, as
		// reconcile-checks does (docs/08, "Installing").
		if shouldSelfInstall() {
			return installCommand(nil, os.Stdin, stdout, stderr)
		}

		usage(stderr)

		return 2
	}

	switch args[0] {
	case "install":
		return installCommand(args[1:], os.Stdin, stdout, stderr)
	case "uninstall":
		return uninstallCommand(stdout, stderr)
	case "inventory":
		return inventoryCommand(args[1:], stdout, stderr)
	case "daemon":
		return daemonCommand(args[1:], stderr)
	case "enroll":
		return enrollCommand(args[1:], stdout, stderr)
	case "status":
		return statusCommand(args[1:], stdout, stderr)
	case "launch":
		return launchCommand(args[1:], stdout, stderr)
	case "resume":
		return resumeCommand(args[1:], stdout, stderr)
	case "stop":
		return stopCommand(args[1:], stdout, stderr)
	case "attach":
		return attachCommand(args[1:], stderr)
	case "update":
		return updateCommand(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "agent-boot: there is no command %q\n\n", args[0])
		usage(stderr)

		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `usage:
  agent-boot install [--roots <dirs>]   install the program, its config and its service (safe to run again)
  agent-boot uninstall                  remove the service and the program; never the config or state
  agent-boot inventory [--config <path>] the folders and sessions it would report, as JSON
  agent-boot daemon [--config <path>]   the service, as systemd runs it
  agent-boot enroll <code>              trade a code from eumaeus's Workbench page for this machine's token
  agent-boot status [--config <path>]   is this machine all right? (exits 1 when it needs a person)
  agent-boot launch <folder> [--name <name>] [--mode <mode>] [--browser] [--prompt <text>] [--trust]
                                        start a session in a listed folder, under Remote Control
  agent-boot resume <session-id> [--name <name>] [--mode <mode>] [--browser] [--prompt <text>] [--trust]
                                        continue a session, in the folder it ran in
  agent-boot stop <session-id or name>  stop a session agent-boot started
  agent-boot attach [name]              show the sessions' terminals in this terminal
  agent-boot attach --new-window        open a terminal window showing them, if any are running
  agent-boot version                    version, system, Go, and the update key's fingerprint
  agent-boot update [--check|--forget]  install a newer release now, or only say whether there is one
`)
}

// quiet is a writer whose failures are not the caller's problem: a log line
// that can't be written to a closed terminal is not a reason to fail the
// command that wrote it.
type quiet struct{ w io.Writer }

func (q quiet) Write(b []byte) (int, error) {
	q.w.Write(b)
	return len(b), nil
}
