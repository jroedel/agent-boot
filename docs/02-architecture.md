# 02: Architecture

## One binary, one user, outbound only

agent-boot is one static Go binary (`CGO_ENABLED=0`) running as a
**systemd user unit** under the account that uses Claude Code. That account
matters for three reasons:

- Claude Code keeps its login and its sessions under the user's home
  (`~/.claude`).
- A session started as another user would be logged in as nobody.
- It would also be unable to resume anything.

So agent-boot runs as the user, never as root and never as a system service
with its own account. sion-backup made the same choice for the same kind of
reason ([08](08-install-update-and-releases.md)).

It makes **only outbound HTTPS calls**, all of them to eumaeus. It listens
only on loopback, for `/healthz` ([09](09-ci-and-operations.md)). Nothing
reaches the machine from outside. A request from the phone waits on eumaeus
until agent-boot asks for it.

## Commands

```
agent-boot                   a downloaded release, run: installs itself (08)
agent-boot install           install or reinstall the program, its config and its service
agent-boot uninstall         remove the service and the program; never the config or state
agent-boot daemon            the service: the poll loop, run by systemd (--config for development)
agent-boot enroll <code>     trade a one-time enrollment code for this machine's token
agent-boot status            this machine's view of itself: version, enrolled?, last contact, sessions
agent-boot inventory         print what would be reported, as JSON, without sending it
agent-boot launch <folder>   the driver's launch, run by hand
agent-boot resume <id>       the driver's resume, run by hand
agent-boot stop <id>         stop a session it started, run by hand
agent-boot attach [name]     show the sessions' terminals at the desk (tmux); --new-window opens a terminal for them
agent-boot update [--check]  self-update now
agent-boot version           version, platform, Go version, the release key's fingerprint
```

`launch`, `resume` and `stop` run the same code that a request from the
phone runs. Being able to run them by hand is how the drivers get built and
tested before eumaeus serves anything (milestone 4 in [01](01-overview.md)).

## The daemon loop

```
start
 ├─ probation / rollback check            (before anything else is wired up; 08)
 ├─ load config (unknown key = error), open state dir, take the lock
 └─ loop
     ├─ every ~5 s:  GET requests (ETag)  → for each: claim → runner/driver → report result → rescan → PUT inventory
     │               running sessions changed since the last scan? → rescan → PUT inventory
     ├─ every ~60 s: GET /machines/me     heartbeat; what eumaeus serves (api.serves)
     ├─ if inventory changed or 15 min stale: PUT inventory
     └─ hourly: self-update check         (may exit 75 for systemd to restart into the new version)
```

**agent-boot sets the pace.** Eumaeus holds no opinion about when a client
asks it anything (its Decision 27). So the intervals are ours: about every
5 seconds for requests, because a person on a phone is waiting, and slower
for everything else. Each request poll is cheap on eumaeus's side
([05](05-eumaeus-api.md), "How fast a phone request is picked up").

**One request at a time.** Requests are handled in order, one at a time. A
launch takes seconds and the user is one person, so concurrency would buy
nothing and add failure modes.

**Inventory is a snapshot, not a stream.** Each scan builds the whole
picture and hashes it. It is sent when the hash changes, and in any case at
least every 15 minutes, so eumaeus can tell "nothing changed" apart from
"not reporting". It is also sent right after every request, so the phone
sees the new session at once, and as soon as a session starts or ends at
the desk, which the request poll notices by listing only the running
sessions ([03](03-inventory.md)).

## Process model: sessions outlive the daemon

A session that agent-boot starts **must not belong to agent-boot's process
tree**. The daemon restarts on every self-update (exit 75, then systemd
restarts it). Under systemd's default `KillMode=control-group`, anything
left in the unit's cgroup is killed with it, so every session would end
every time a release lands.

So every session runs **as a window in one shared tmux server**, which has
a user unit of its own (`agent-boot-tmux.service`, a transient one). Inside
that window, the agent runs in **its own transient systemd scope**
(`systemd-run --user --scope --unit=agent-boot-session-<id>`). This is the
same for every driver, not only Claude Code. It gives three things:

- restarting, updating or stopping agent-boot never touches a session;
- stopping a session is stopping its scope, which reliably takes the whole
  process tree with it;
- at the desk, `agent-boot attach` shows every session, one window each,
  and can open by itself at login.

[04](04-drivers.md) has the details.

## The code's layout

This repository uses the same Ardan Labs layering as its siblings
(reconcile-checks, sum-app, eumaeus):

```
cmd/agent-boot/                         main, the commands, wiring, the probation check
app/domain/requestapp/                  the eumaeus conversation: requests into runner calls and results, heartbeat, inventory, backoff
business/domain/inventory/inventorybus/ folders + sessions → a snapshot and its hash
business/domain/driver/                 the Driver interface and the runner (tmux window + scope) all drivers share ([04])
business/domain/driver/claudecode/      the Claude Code driver
business/domain/companion/browser/      the browser companion: make sure Chrome is up before an agent that wants it ([04])
business/sdk/eumaeus/                   the client for /api/workbench/v1 ([05])
foundation/                             no domain words: selfupdate, logger, lockfile, paths, gitinfo, systemd, tmux, web (healthz)
docs/                                   the reasoning that does not fit in a comment
scripts/                                build, release, release key, release version, self-update e2e
```

The rule that makes the layering worth having: **an app package never
imports another app package, and nothing in `foundation/` knows a domain
word.** For example, `foundation/tmux` starts a detached tmux session with a
command; it doesn't know what Claude is.

Most of `foundation/selfupdate`, `scripts/releaseversion` and
`scripts/releasekey` is copied from reconcile-checks, with the Windows
rename code removed.

## Where files live

agent-boot follows XDG:

| Path | What |
|---|---|
| `~/.local/bin/agent-boot` | The binary. It lives where its own user can write, so it can replace itself. `.new`, `.old`, `.probation` and `.refused` sit beside it. |
| `~/.config/agent-boot/config.toml` | The settings, written by a person ([08](08-install-update-and-releases.md)). |
| `~/.local/share/agent-boot/` | State, in a 0700 directory: `machine-token` (0600); `started.json`, the record of sessions this agent-boot started, and its lock; `healthz.addr`, where `/healthz` listens; and `status.json`, what the daemon last did, for `agent-boot status` ([09](09-ci-and-operations.md)). |
| `~/.config/systemd/user/agent-boot.service` | The daemon's unit. |
| `$XDG_RUNTIME_DIR/agent-boot-tmux.sock` | The socket of the shared tmux server that holds every session's terminal. The server runs as a transient unit, `agent-boot-tmux.service`, started when a session needs it, so it has no unit file ([04](04-drivers.md)). |
| `~/.config/autostart/agent-boot-attach.desktop` | With `autostart_attach`: opens the sessions' terminals at desktop login, when any are running. The service keeps it in line with the config ([04](04-drivers.md)). |
| The journal | Logs (`journalctl --user -u agent-boot`). |

The record of sessions agent-boot started matters: it is how `stop` knows
which sessions it may stop ([07](07-security.md)). It is a small JSON file,
not a database. If it is lost, the only consequence is that older sessions
can no longer be stopped from the phone.

## Configuration

`config.toml` uses TOML, as the sibling projects do. **An unknown key stops
the program at start**, so a misspelled `roots` never quietly searches
nothing. It has no secrets: the machine token is in its own file.

```toml
machine_name = "desk"                 # shown on the phone; defaults to the hostname
eumaeus_url  = "https://terraboskamp.org"
log_level    = "info"

roots = ["/opt/projects"]             # required; no default
max_depth = 3
exclude = []                          # globs never treated as folders
include = []                          # paths always treated as folders

[drivers.claude-code]
enabled = true
allowed_permission_modes = ["manual", "acceptEdits", "plan"]
default_permission_mode = "manual"
resumable_max_age = "14d"
allow_trust_from_phone = true         # the phone may say "I trust this folder" (04)
allow_opening_prompt = true           # a launch from the phone may carry its first message (07)
send_titles = true

[eumaeus]
enabled = false                       # on once eumaeus serves its side (05)

[companions.browser]
enabled = true
browser_command = ["google-chrome"]

[desk]
popup_on_launch = true                # a window pops up for each session started while logged into the desktop
autostart_attach = true               # open the sessions' terminals at desktop login
# desk_terminal = ["ptyxis", "--new-window", "--"]   # optional; default is xdg-terminal-exec

[dev]
prefix = "abdev"                      # development only: its own tmux socket and unit names
```

The full, commented example is `deploy/config.example.toml`, and a test
makes sure it always loads.

## Open questions

- Is the record of started sessions worth keeping across a reinstall, or is
  "lost on reinstall" fine?
- *Settled (2026-11-29):* `/healthz` stays. Probation uses it
  ([08](08-install-update-and-releases.md)), and so does `agent-boot status`
  to tell whether the service is running ([09](09-ci-and-operations.md)).
