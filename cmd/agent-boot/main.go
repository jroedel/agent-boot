// Command agent-boot brings coding agents online on this machine, on request,
// and keeps eumaeus told what is here (docs/01-overview.md).
//
// systemd runs `agent-boot daemon`; the rest of the command line is for a
// person at the machine and for development (docs/02-architecture.md,
// "Commands"):
//
//	agent-boot daemon [--config <path>]   the service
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
		usage(stderr)
		return 2
	}

	switch args[0] {
	case "daemon":
		return daemonCommand(args[1:], stderr)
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
  agent-boot daemon [--config <path>]   the service, as systemd runs it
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
