# 04: Drivers

A driver is everything agent-boot knows about one kind of coding agent. The
rest of the program only knows the interface, so a second agent means a
second driver, with no change to the poll loop, the eumaeus client or the
inventory.

**There is one driver: `claude-code`.** Other drivers are named in
[10 Later](10-later.md), and nothing is built for them until one is actually
wanted.

## The interface

```go
type Driver interface {
    Name() string                         // "claude-code"
    Check(ctx) Capabilities               // installed? logged in? version? what it can do
    Sessions(ctx) ([]Session, error)      // running + resumable, for the inventory (03)
    Launch(ctx, LaunchSpec) (Started, error)
    Resume(ctx, ResumeSpec) (Started, error)
    Stop(ctx, sessionID string) error
}
```

- `Capabilities` is reported in the inventory, so the phone can say "the
  laptop has no Claude Code" instead of letting a launch fail. It includes
  the agent's version, whether it is logged in, the permission modes allowed
  on this machine, and whether this driver can resume and stop.
- `LaunchSpec` holds a folder (already checked to be in the inventory, see
  [07](07-security.md)), an optional session name and an optional permission
  mode.
- `ResumeSpec` holds a session ID and the same optional fields.
- `Started` is what goes back to the phone: the agent's session ID, the name
  to look for in the Claude app, when it started, and how to attach at the
  desk.

A driver turns its own failures into **one sentence a person can act on**,
such as "Claude Code is not logged in on desk: run `claude` there once", and
never a stack trace or an exit code. That sentence is what the phone shows.

## The Claude Code driver

### Launch

For a launch of folder `F`, named `N` (default: the folder's name),
agent-boot runs:

```
systemd-run --user --scope --unit=agent-boot-session-<short-id> --collect \
  tmux -L agent-boot-<short-id> new-session -d -s <short-id> -c F \
    claude --remote-control N [--permission-mode M]
```

Each part has a reason:

- **`claude --remote-control N`** starts an ordinary interactive session that
  can also be driven from the Claude app, under the name `N`. This is the
  whole point. Remote Control is what carries the conversation, through the
  user's own Claude account, and agent-boot never sees it.
- **tmux**, because an interactive Claude Code session needs a terminal, and
  a daemon has none. A detached tmux session supplies one, and a person at
  the desk can attach to the same session later.
- **One tmux server per session (`-L agent-boot-<short-id>`)**, because a
  shared tmux server would live in the cgroup of whichever launch started it
  first. Stopping that one session's scope would then kill every session.
- **`systemd-run --user --scope`** puts the session in its own cgroup,
  outside `agent-boot.service`, so restarting or updating agent-boot never
  ends a session ([02](02-architecture.md), "Process model"). Stopping the
  scope ends the whole tree. `--collect` cleans up the unit after a failure.

`<short-id>` is a short random ID that agent-boot assigns at launch. The
agent's own session ID is only known once Claude Code has started. The
driver finds it by watching for the new process's `~/.claude/sessions/<pid>.json`,
matched by the tmux pane's PID, for up to about 20 seconds. It then records
the pairing (short ID, session ID, scope unit) in its started-sessions file.

**A launch succeeds** once that session file exists and says Remote Control
is attached. If either is missing after the timeout, the scope is stopped
and the launch is reported as failed, with the last lines of the tmux pane
as the reason. A half-started session that the phone can't reach is worse
than a clear failure.

### Resume

This is the same command with `--resume <session-id>`:

```
… claude --remote-control N --resume <session-id> [--permission-mode M]
```

A resume is **refused if the session is running**: two processes on one
transcript would interleave writes. It is also refused if the session's
recorded `cwd` no longer exists. The resumed session runs in the folder
where it was recorded, never in a folder the request names.

### Stop

agent-boot only stops sessions **it started**, meaning those listed in its
own started-sessions file. Stopping one runs
`systemctl --user stop agent-boot-session-<short-id>.scope`, which sends
SIGTERM to the tree and then SIGKILL after systemd's timeout. A session
started at the desk is never stopped from the phone ([07](07-security.md)).

### Permission modes

The phone may ask for a permission mode. The machine decides which ones are
possible: `allowed_permission_modes` in the config (default `manual`,
`acceptEdits` and `plan`). A request for a mode outside that list is
refused, not downgraded. `bypassPermissions` is possible only on a machine
whose owner added it to the list by hand. The server can never widen what
the machine allows.

The names are Claude Code's own. CLI 2.1.332 accepts `acceptEdits`, `auto`,
`bypassPermissions`, `manual`, `dontAsk` and `plan` for
`--permission-mode`, but `claude remote-control --help` still says
`default` where the main CLI says `manual`. The driver checks a mode
against the installed CLI's own list at start, and reports what it accepts
in `Capabilities`, rather than hard-coding the list.

### Failures and what the phone is told

| Situation | Reported as |
|---|---|
| `claude` not on PATH for the user unit | "Claude Code isn't installed for <user> on <machine>." |
| Not logged in | "Claude Code isn't logged in on <machine>: run `claude` there once." |
| tmux missing | "tmux isn't installed on <machine>." |
| Folder gone since the last inventory | "<folder> no longer exists on <machine>." |
| No session file within the timeout | "Claude Code started but didn't come up; last output: …" |
| Remote Control not attached | "The session started without Remote Control; it was stopped. Last output: …" |

## Open questions

- **`claude --bg` instead of tmux.** Claude Code has its own background
  sessions (`claude --bg`, `claude agents`, `attach`, `stop`). If a
  background session can run with Remote Control, it could replace the
  tmux-and-scope arrangement entirely, and survive agent-boot restarts
  without help. `claude --bg --resume <id>` already continues a session in
  the background, or starts a copy if the session is running. This needs
  trying before the driver is written.
- **tmux isn't installed on the first machine** (checked 2026-11-28). If
  the tmux route stays, the install script has to say so, or install it.
- **Taking over a desk session.** A session running at the desk without
  Remote Control can be listed but not reached from the phone, and resuming
  it is refused while it runs. Is "stop it at the desk, then resume it from
  the phone" an acceptable answer, or should there be a way?
- **A link instead of a name.** The running session's file has a
  `bridgeSessionId` once Remote Control is attached. If that maps to a stable
  claude.ai URL, the phone could get a link that opens the session, rather
  than a name to look for.
- **`claude remote-control` server mode** (`--spawn same-dir|worktree|session`)
  keeps a long-running process in a folder, from which the Claude app can
  start sessions itself. Should a launch start that instead of a single
  session? It would mean one launch per folder rather than per session.
