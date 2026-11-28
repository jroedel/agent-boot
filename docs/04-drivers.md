# 04: Drivers

A driver is everything agent-boot knows about one kind of coding agent. The
rest of the program only knows the interface, so a second agent means a
second driver, with no change to the poll loop, the eumaeus client or the
inventory.

**There is one driver: `claude-code`.** Other drivers are named in
[10 Later](10-later.md), and nothing is built for them until one is actually
wanted.

## Drivers say what to run; the runner decides how

**Every driver shares one way of running a session**, described under
"The terminal layer" below: a tmux window inside a systemd scope. A driver
never starts a process itself. It supplies the command line, and the runner
does the rest. So:

- every agent, Claude Code or not, gets the same answers to "where does its
  terminal come from?", "does it survive agent-boot updating itself?" and
  "how do I see it at the desk?";
- a second driver is mostly a command line and a way to discover sessions;
- stopping a session is the same for every driver, so stopping isn't part
  of the driver at all.

That shared layer is why tmux was chosen over Claude Code's own background
sessions (`claude --bg`, `claude attach`). Those might work, but only ever
for Claude Code. Any CLI agent can run in a terminal.

## The interface

```go
type Driver interface {
    Name() string                                  // "claude-code"
    Check(ctx) Capabilities                        // installed? logged in? version? what it can do
    Sessions(ctx) ([]Session, error)               // running + resumable, for the inventory (03)
    LaunchCommand(LaunchSpec) (Command, error)     // argv + working directory, from fixed parts
    ResumeCommand(ResumeSpec) (Command, error)
    WaitReady(ctx, pid int) (Started, error)       // has the agent come up and become reachable?
}
```

- `Capabilities` is reported in the inventory, so the phone can say "the
  laptop has no Claude Code" instead of letting a launch fail. It includes
  the agent's version, whether it is logged in, the permission modes allowed
  on this machine, and whether this driver can resume.
- `LaunchSpec` holds a folder (already checked to be in the inventory, see
  [07](07-security.md)), an optional session name and an optional permission
  mode.
- `ResumeSpec` holds a session ID and the same optional fields.
- `Command` is an argument list and a directory, never a shell string
  ([07](07-security.md)).
- `WaitReady` is given the PID of the process in the terminal. It answers
  with what goes back to the phone: the agent's session ID, the name to look
  for in the Claude app, and when it started. The runner adds how to view it
  at the desk.

A driver turns its own failures into **one sentence a person can act on**,
such as "Claude Code is not logged in on desk: run `claude` there once", and
never a stack trace or an exit code. That sentence is what the phone shows.

## The terminal layer (every driver)

### Why a terminal at all

An interactive coding agent expects a terminal to draw on and read keys
from. agent-boot is a service and has none. tmux provides one that keeps
running with nobody watching. A person at the desk can later bring it up in
a window (`agent-boot attach`), and closing that window leaves the session
running.

### One tmux server, in a unit of its own

All sessions live in **one tmux server** on its own socket
(`tmux -L agent-boot`), run by its own user unit, `agent-boot-tmux.service`,
with `exit-empty off` so it stays up with no sessions. agent-boot starts
that unit before a launch if it isn't running.

The server gets a unit of its own because whoever starts a tmux server owns
it. Started from inside `agent-boot.service`, the server would be in that
unit's cgroup, and every self-update restart (exit 75) would kill it, and
with it the terminal of every session.

One server, rather than one per session, is what makes the desk view easy:
attach once and every session is a window, with tmux's usual keys to move
between them.

### Each session: a tmux window holding a systemd scope

For a launch, the runner asks the driver for its command and runs:

```
tmux -L agent-boot new-window -d -t agents -n <name> -c <dir> \
  systemd-run --user --scope --unit=agent-boot-session-<short-id> --collect -- \
    <the driver's command>
```

- **The tmux window** is the session's terminal.
- **`systemd-run --user --scope`** runs the command in the foreground, so it
  keeps the window as its terminal, but it puts the process tree in its own
  cgroup. Stopping one session is then stopping its scope, which reliably
  takes the agent and every child process it started, without touching the
  tmux server or any other session. `--collect` cleans up the unit after a
  failure.
- **`<short-id>`** is a short random ID the runner assigns. It names the
  scope and is recorded in the started-sessions file, together with the
  driver's session ID once `WaitReady` returns it.

**A launch succeeds** when `WaitReady` does. If it fails or times out, the
runner captures the window's last lines (`capture-pane`) as the reason,
stops the scope, and reports the failure. A half-started session that the
phone can't reach is worse than a clear failure.

### Stop

agent-boot only stops sessions **it started**, meaning those listed in its
started-sessions file. Stopping one runs
`systemctl --user stop agent-boot-session-<short-id>.scope`, which sends
SIGTERM to the tree and then SIGKILL after systemd's timeout. The window
closes when its process ends. A session started at the desk is never
stopped from the phone ([07](07-security.md)).

### Seeing it at the desk

- **A window pops up when the phone starts a session.** After a launch or
  resume succeeds, if this user is logged into the desktop, agent-boot
  opens a terminal window showing the new session. It does this whether the
  request came from the phone or from the command line. "Logged into the
  desktop" means `graphical-session.target` is active in the user's systemd
  manager. The desktop has then put `DISPLAY`/`WAYLAND_DISPLAY` into that
  manager's environment, so a program started from it can open a window.
  The terminal is started with `systemd-run --user --collect`, so it
  belongs to neither agent-boot nor the session, and closing the window
  never stops the session. When nobody is logged into the desktop, nothing
  happens and the launch succeeds as usual. Opening the window is extra, so
  if it fails, that is logged and doesn't fail the launch.
- **At desktop login** (optional), the installer can add
  `~/.config/autostart/agent-boot-attach.desktop`. It opens one terminal
  running `agent-boot attach`, so sessions started while nobody was
  logged in are on the screen too.
- `agent-boot attach [name]` is what both of those run, and what a person
  types. It joins the shared server through a **grouped session**
  (`tmux -L agent-boot new-session -t agents`, removed when its window
  closes) and selects that session's window if a name is given. With
  grouped sessions, each window on the screen shows its own session.
  Without them, every attached terminal would follow whichever window was
  selected last.

`desk_terminal` in the config sets which terminal program to use (default
`gnome-terminal --`), and `popup_on_launch` can turn the pop-up off.

The window at the desk and the phone drive the same session, and either one
can type. **What matters is that work can carry on at the machine as soon
as I sit down**, not when the window first appears. So a locked screen
changes nothing: the window opens behind the lock screen like any other,
and is there when I log in.

## Companions: a browser for the agent

Some agents work better with something beside them. For Claude Code, that
is a Chrome window it can drive (Claude in Chrome, `claude --chrome`). Today
that is fiddly to get right by hand. The session has to be started with
the flag, and it often only connects if Chrome was already open when Claude
Code started. From the phone, with nobody at the desk to open Chrome first,
it is out of reach.

### A companion, not a driver

A browser has no sessions to list, resume or stop, and nobody launches one
on its own from the phone. It exists for an agent's session. Making it a
driver would mean fake answers to half of the driver interface. So it gets
a smaller interface of its own, kept just as separate:

```go
type Companion interface {
    Name() string                    // "browser"
    Check(ctx) Availability          // installed? set up? is there a desktop to show it on?
    Ensure(ctx) error                // make sure it is running and ready, starting it if not
}
```

A driver says which companions it can use and how. The Claude Code driver
maps `browser` to `--chrome`. A request asks for a companion by name
(`companions: ["browser"]`). The runner calls `Ensure` **before** starting
the agent, then adds the driver's flag. That order is the fix for "only
works if Chrome was already open".

### The browser companion

- **Starting Chrome:** if no Chrome is running for this user, `Ensure`
  starts it (`browser_command`, default `google-chrome`) with
  `systemd-run --user --collect`. Like the pop-up terminal, it then belongs
  to neither agent-boot nor the session, and it keeps running after the
  session ends. It uses the user's normal Chrome profile, because that is
  where the Claude extension is installed and signed in.
- **Ready means** Chrome is running and the extension's native messaging
  host is registered (`~/.config/google-chrome/NativeMessagingHosts/`).
  How to tell that the extension has actually connected, rather than
  waiting a fixed few seconds, is the first thing to find out in testing.
- **A desktop is required.** Chrome needs a screen to open on, so the
  browser is available only while the user is logged into the desktop
  (`graphical-session.target`, as for the pop-up). If nobody is logged in,
  a launch that asked for the browser **fails with a clear sentence**
  ("Nobody is logged into the desktop on desk, so there's no browser: start
  without it, or log in first"). It does not quietly start without the
  browser, because the person asked for it.
- **Availability is reported** in the inventory, per machine. The phone can
  then see "browser: available", "not logged into the desktop" or "Claude
  extension not set up" before asking.

### Needs testing before it is built

- Does `claude --remote-control N --chrome` connect reliably once Chrome is
  running, and how soon after Chrome starts?
- What is a dependable readiness signal for the extension?
- Does Claude Code's own `/chrome` setting interact with the flag?
  `claude remote-control --help` says sessions started from a project
  follow the machine's `/chrome` setting.
- What happens to the connection when Chrome is closed while a session is
  using it, and when it is opened again?

## The Claude Code driver

### Launch

The command for a launch of folder `F`, named `N` (default: the folder's
name):

```
claude --remote-control N [--permission-mode M]        (in F)
```

`claude --remote-control N` starts an ordinary interactive session that can
also be driven from the Claude app, under the name `N`. This is the whole
point. Remote Control carries the conversation, through the user's own
Claude account, and agent-boot never sees it.

`WaitReady` watches for the process's `~/.claude/sessions/<pid>.json`, for
up to about 20 seconds. It is ready once that file exists and shows Remote
Control attached (`bridgeSessionId`). The session ID comes from that file.

### Resume

This is the same command with `--resume <session-id>`, run in the session's
recorded `cwd`:

```
claude --remote-control N --resume <session-id> [--permission-mode M]
```

A resume is **refused if the session is running**: two processes on one
transcript would interleave writes. It is also refused if the session's
recorded `cwd` no longer exists. The resumed session runs in the folder
where it was recorded, never in a folder the request names.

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

- **More than one session wanting the browser.** One Chrome serves several
  sessions through the same extension. Is that fine, or do they get in each
  other's way?
- **tmux isn't installed on the first machine** (checked 2026-11-28). The
  install script has to install it or say so.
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
