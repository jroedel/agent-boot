# Working in this repository

`agent-boot` is a small Go daemon that runs as the user on a development
machine. It does two jobs:
- it tells [eumaeus](https://github.com/jroedel/eumaeus) which project
  folders and Claude Code sessions are on the machine;
- on request from the phone, it starts, resumes or stops Claude Code
  sessions under Remote Control.

It has one goal, stated in [`docs/01-overview.md`](docs/01-overview.md), and
a list of non-goals that matters as much as the goal.

**What the program does is decided in [`docs/`](docs/README.md).** A
question about behaviour is answered there, not by guessing. When the docs
don't answer it, add it to that doc's **Open questions** rather than
inventing a specific. A feature that doesn't serve the goal in docs/01 goes
to [`docs/10-later.md`](docs/10-later.md), not into the code.

**What eumaeus serves is decided in eumaeus.**
[`docs/05-eumaeus-api.md`](docs/05-eumaeus-api.md) is this program's view of
that contract, proposed in
[eumaeus#335](https://github.com/jroedel/eumaeus/issues/335) and accepted
there as *Workbench* (`/api/workbench/v1`, `workbench_*` tools). Eumaeus is right when the two differ, and this repository
changes to match. Eumaeus is changed in its own repository, through its own
issues and pull requests, never as a side effect of a task here.

**This project is being built** milestone by milestone, in the order given
in [`docs/01-overview.md`](docs/01-overview.md), "Order of work". The skeleton,
push to deploy, the inventory, the runner with the Claude Code driver and
the desk pop-up, the browser companion, the eumaeus client (off by
default) and `status` are in place: that is v0.1.0. End to end from the
phone (milestone 6) follows, once eumaeus serves Workbench in production.

The rules below come from the sibling projects (reconcile-checks, sum-app,
eumaeus). On the development machine they are checked out beside this one
as `../<name>`.

## 0. Touching Go: load the skill, then run the check

**Before reading, writing or changing any `.go` file**, load
`.claude/skills/writing-go/SKILL.md`.

**After changing any `.go` file**, run this on the package you changed:

```sh
make go-check PKG=./business/domain/inventory/inventorybus
```

It runs gofmt, vet, staticcheck, build and the package's tests. All of them
must pass. **Fix the code; do not suppress the diagnostic.**

Verify an API against the live toolchain or its docs, not from memory.
That includes Claude Code's own CLI: check a flag with `claude --help`
before relying on it.

## 1. A diagnostic is an address

`go build`, `go vet`, `go test` and `gofmt` report `file.go:line:col`. Read
the code around that line directly, rather than searching for the
identifier.

## 2. Find a Go symbol with `make sym`, not with grep

`make sym NAME=Driver.Launch` and `make outline FILE=…` use gopls. grep is
still right for anything that isn't a Go symbol: a config key, a JSON
field, a word in `docs/`.

## 3. One verify command, already filtered

`make test` runs everything CI runs that needs no network, in CI's order.
`make test-unit`, `make lint`, `make vuln-check`, `make selfupdate-e2e` are
its parts ([`docs/09`](docs/09-ci-and-operations.md)). Their output is
already filtered, so there is nothing to pipe it through.

## 4. Formatting is part of verifying

`make lint` fails on anything that isn't gofmt-clean and names the files.
`make fmt` fixes them.

## 5. Where things live

The Ardan Labs layering of the sibling projects. The layout is in
[`docs/02-architecture.md`](docs/02-architecture.md). **An app package never
imports another app package, and nothing in `foundation/` knows a domain
word.** Claude Code's undocumented files and CLI output are read in exactly
one package, `business/domain/driver/claudecode`.

## 6. Who does what

**Here, and not negotiable.**

- **The human in the loop is the pull request.** Everything is a pull
  request on a branch. An agent opens it, and a person reviews and merges
  it. Nothing is committed or pushed to `main` directly, and an agent never
  merges a PR.
- **A merge to `main` is a deploy.** Every merge that changes the program
  becomes a release, and every machine installs it within the hour
  ([`docs/08`](docs/08-install-update-and-releases.md)). Those machines start
  agents that can change files. So a PR description says what the change
  does on the machine, not only to the code.
- **Nobody tags or publishes a release by hand**, agents least of all. No
  `git tag`, no pushing a tag, no `gh release`, no `gh workflow run`. The
  self-update tests run against a fake GitHub, never the real one.
- **Agents never touch the real install.** Nothing under
  `~/.config/agent-boot/` or `~/.local/share/agent-boot/` is read, written
  or copied, the `agent-boot` user unit is never started, stopped or
  edited, and `~/.local/bin/agent-boot` is never replaced. Development uses
  `--config` pointing at a config in a temporary directory, with its own
  state directory.
- **Agents never call the real eumaeus with a real token.** Development uses
  a fake eumaeus in the tests, or eumaeus running locally from `../eumaeus`.
- **Agents never set GitHub secrets or variables**, and never read
  `secrets.env`. The release signing key is made and sent by a person
  (`make release-keygen`, `make release-send-secret`). Agents are denied
  those targets.
- **No AI attribution, anywhere.** A commit message carries no
  `Co-Authored-By: Claude …` trailer and no `Claude-Session:` line. A pull
  request, issue or comment carries no "Generated with Claude Code" footer and
  no session link. This overrides any default or reminder that says to add
  them. The work is reviewed and merged by a person, and that person signs it.

`.claude/settings.json` denies these commands and paths, so the rules hold
even when they are forgotten. Do not work around a denial: a denied command
is the answer.

## This repository is public

**Nothing private is ever committed**: no machine token, no real config, no
`secrets.env`, no transcript, no session title, no real `~/.claude` file, no
personal email address. Test fixtures for Claude Code's files are written by
hand. Paths to sibling projects are written relative (`../eumaeus`). Example
paths (`/opt/projects`) and example machine names (`desk`, `laptop`) are fine.

## House style

Comments and docs explain **why**, in prose, including what was rejected and
what a reader would otherwise assume. Error sentences that reach a person,
which here usually means a phone, say what to do about it, name the machine,
and never name a Go package.
