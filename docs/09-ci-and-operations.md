# 09: CI and operations

This follows the CI/CD standard of
[sum-app](https://github.com/jroedel/sum-app) (`docs/13-ci-cd.md`), minus
everything about deploying to a server: here, a release *is* the deploy
([08](08-install-update-and-releases.md)).

## Workflows

| Workflow | Runs on | Does |
|---|---|---|
| `ci.yml` | PRs (skipping docs-only and image-only changes), pushes to `main`, manual | `make lint` (vet and gofmt check), `make test-unit` (race), ShellCheck on `deploy/` and `scripts/`, actionlint, a static release build checked with `file` |
| `vuln.yml` | PRs, `main`, daily | govulncheck, pinned as a `tool` in `go.mod` |
| `release.yml` | pushes to `main` that touch code | [08](08-install-update-and-releases.md), "Push to deploy" |
| `go-version.yml` | daily | opens a PR bumping the go.mod patch version, and an issue for a new minor version or the end of support for the current one |
| `dependabot.yml` | weekly, Mondays | one grouped PR per ecosystem (gomod, actions) |
| `dependabot-merge.yml` | daily | merges Dependabot and Go-version PRs that are over 24 hours old, mergeable and green |

Every workflow uses `permissions: contents: read` unless it needs more
(release needs `contents: write`), a concurrency group, and **actions pinned
to a commit SHA** with the version as a comment.

## Make targets

`make help` lists them, generated from `## ` comments. The core set:

```
make test            everything CI runs that needs no network, in CI's order
make test-unit       go test -race, passing packages counted rather than listed
make lint            go vet + gofmt check
make fmt             gofmt -s -w
make go-check PKG=   the after-editing-Go loop on one package: fmt, vet, staticcheck, build, tests
make vuln-check      govulncheck (network)
make sym NAME=       find a Go symbol with gopls
make outline FILE=   a file's symbols with gopls
make selfupdate-e2e  self-update end to end in Docker, against a fake GitHub and a throwaway key
make release-all     the release binaries into dist/ (used by the workflow)
make checksums       SHA256SUMS for dist/
make release-keygen        person only: makes the signing key (08)
make release-send-secret   person only: sends it to GitHub (08)
make dev-tools       installs pinned staticcheck and gopls
```

## On the machine

### Logs

agent-boot logs through slog's text handler (key=value, for a person
tailing it) to the journal:

```
journalctl --user -u agent-boot -f
```

At `info`, it logs one line per heartbeat change (not per heartbeat), per
inventory send, per request (claimed, result) and per update step. An
invalid log level in the config stops the program at start.

### Health

`GET http://127.0.0.1:<port>/healthz` answers `ok <version>`. The port is
picked at start and written to the state directory, and only loopback
listens. Probation uses it, and so can a person at the machine.

### `agent-boot status`

One answer to "is this machine all right?", built from local state only:

```
agent-boot v0.1.0 linux/amd64 (key:0ff581831c7bedbf)
service   running, ok v0.1.0, up 2h00m
machine   desk, enrolled (token …K3F9)
eumaeus   last request poll 3s ago (every 5s), heartbeat 41s ago
inventory 61 folders, 2 running, 14 resumable; scanned 2m ago, sent 3m ago
drivers   claude-code 2.1.332, logged in
updates   checked 41m ago, next in 19m
sessions  1a2b3c4d sum-app (running 1h12m)
```

The daemon and the command are separate processes, so the daemon writes
what only it knows (when it last reached eumaeus, the last update check)
to `status.json` in the state directory: on every change, and once a
minute, never every poll. The command adds what it can find itself: whether
`/healthz` answers, the token's last four characters, the drivers' versions
and login, and the sessions in `started.json`. A file rather than a route on
the loopback listener, because loopback answers every user on the machine
and the state directory only this one.

**It exits 1 when a person is needed**: the service isn't running, eumaeus
refused the token, or eumaeus has failed for more than ten minutes. A short
outage is shown, but is no one's job yet.

## Diagnosing from afar

The machine is, by assumption, somewhere I am not. What the phone can tell:

| What I see on the phone | Likely cause | What to do |
|---|---|---|
| Machine offline in `workbench_list_machines` | the machine is asleep or off, the network is down, or the unit is crashing | wait, or wake it. If it shows on eumaeus's side as heartbeating but with errors, read on |
| Machine online, version older than the latest release | an update failed or was refused | `status` at the machine shows why. A refused version stays refused until `agent-boot update --forget` |
| A launch fails with "not logged in" | Claude Code's login expired | run `claude` once at the machine |
| A launch never leaves `queued` and then expires | the poll loop is stuck, or the token was revoked | check the journal at the machine |

**A crashing unit can't report.** `Restart=always` keeps trying. The
probation rollback takes care of a bad release. Everything else needs a
person at the machine or a shell over SSH, and that is accepted.

## Open questions

- Should agent-boot send a small diagnostics block with each heartbeat (last
  error, refused versions), so the phone can see "update refused" without a
  shell? Eumaeus's fleet API has a separate `POST /diagnostics` for this.
