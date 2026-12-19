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
    Running(ctx) ([]string, error)                 // IDs of the running sessions; cheap, asked every few seconds
    LaunchCommand(LaunchSpec) (Command, error)     // argv + working directory, from fixed parts
    ResumeCommand(ResumeSpec) (Command, error)
    Ready(pid int) (Started, error)                // has the agent come up and become reachable? NotReady while not yet
    TrustPrompt(screen string) (shown bool, keys []string) // is it asking to trust its folder, and how to say yes
    FolderTrust(folder) Trust                      // trusted | not_trusted | not_applicable
    FolderFlags(folder) []Flag                     // this agent's safety checks (03)
}
```

- `Capabilities` is reported in the inventory, so the phone can say "the
  laptop has no Claude Code" instead of letting a launch fail. It includes
  the agent's version, whether it is logged in, the permission modes allowed
  on this machine and the default one, whether this driver can resume, and
  whether it takes an opening prompt from the phone. For Claude Code,
  "logged in" is `claude auth status --json`, Claude Code's own answer,
  asked at most once a minute. Only its `loggedIn` field is read; the same
  output carries the account's email address, which is never kept or sent.
- `Running` is a second, smaller question beside `Sessions`: which sessions
  are running now, by ID. It is asked with every request poll, so that a
  session started or closed at the desk reaches the phone within seconds
  ([03](03-inventory.md), "Searching"). `Sessions` reads every transcript
  in the window, which is fine every few minutes and not every few seconds.
- `LaunchSpec` holds a folder (already checked to be in the inventory, see
  [07](07-security.md)), a session name, a permission mode, the companions
  the runner has already made ready, and an optional opening prompt, which
  becomes the session's first message ([07](07-security.md), "An opening
  prompt"). Trust is settled by the runner before the driver is asked
  ("Folder trust" below).
- `ResumeSpec` holds a session ID and the same optional fields.
- `Command` is an argument list and a directory, never a shell string
  ([07](07-security.md)).
- `Ready` is given the PID of the process in the terminal, and the runner
  asks it again every fraction of a second until it answers or the runner's
  deadline passes. It answers with what goes back to the phone: the agent's
  session ID, its link where it has one, and when it started. Until then it
  answers `NotReady` with the sentence to use if the agent never comes up.
  The runner adds the name and how to view the session at the desk. The
  runner does the waiting, not the driver, because while it waits it also
  watches the screen for the trust prompt and the window for an agent that
  exited.
- `TrustPrompt` reads the window's screen. It is the only place that knows
  what the agent's trust prompt looks like ("Folder trust" below).

A driver turns its own failures into **one sentence a person can act on**,
such as "Claude Code is not logged in on desk: run `claude` there once", and
never a stack trace or an exit code. That sentence is what the phone shows.

## Folder trust (every driver)

Claude Code asks before working in a folder it hasn't been told to trust.
Other CLI agents have the same idea under their own names (Gemini CLI's
trusted folders, and Codex asking whether to trust a directory, for
example). So trust is part of the driver interface, not something special
to Claude. A driver whose agent has no such idea answers `not_applicable`,
and the rest of this section doesn't apply to it.

**The first launch in an untrusted folder fails, on purpose.** I decide
whether to trust a folder, not the code, and not the phone's Claude on my
behalf:

1. A launch arrives for a folder the driver reports as `not_trusted`, and
   without `TrustFolder`. The runner **refuses it before starting
   anything**. The result is a failure with the code `folder_not_trusted`,
   the sentence "<folder> isn't trusted by Claude Code on <machine> yet",
   and the folder's flags ([03](03-inventory.md), "Safety checks").
2. The phone shows me that, flags included, and asks whether I trust the
   folder.
3. If I say yes, the phone sends the launch again with `trust_folder: true`.
4. The runner starts the agent. When the agent shows its trust prompt, the
   driver answers it in the terminal with the agent's own "yes, I trust this
   folder". The agent records the trust itself, so the next launch there is
   ordinary.

If the trust state couldn't be read beforehand and the prompt appears
anyway, the launch fails the same way at step 1, after the session is
stopped.

**A resume goes through the same steps.** The folder was trusted when the
session first started, but trust can be withdrawn later, or the folder
replaced by a fresh clone. So the runner checks the recorded folder's trust
again before every resume. An untrusted folder fails with
`folder_not_trusted` and its flags, and the phone asks before resuming with
`trust_folder: true`.

**A subfolder of a trusted folder counts as trusted.** On the first
machine, `/opt/projects` itself is trusted, so every project under it is.
That is believed to match how Claude Code's prompt behaves, but it hasn't
been checked yet. If it is wrong, the runner still recognises the prompt on
the screen and fails the launch with `folder_not_trusted`, so the mistake
costs a retry, not a stuck session.

**The driver answers the prompt and never edits the agent's files.** For
Claude Code, the trust flag lives in `~/.claude.json`, and every running
Claude Code process writes that file. Editing it from outside would race
them and could lose someone's settings. Answering the agent's own prompt
does nothing that a person at the keyboard wouldn't. Recognising the prompt
on the screen is fragile, so it lives in the driver alone, tested against
recorded screens. A change in the prompt should break exactly one test.

**What the prompt looks like** (recorded 2026-11-28, Claude Code 2.1.332):
"Quick safety check: Is this a project you created or one you trust?",
then two choices, **"No, exit" first and selected**, and "Yes, I trust this
folder" below it. So the driver never just presses Enter, which would
answer no. It finds the line with the cursor (`❯`) and the line with the
yes label, sends Down or Up to get from one to the other, then Enter. The
runner answers at most once every two seconds, three times in all, and
only when the request said `trust_folder`. If the prompt appears without
it, the session is stopped and the launch fails with
`folder_not_trusted`.

A machine can refuse trust from afar entirely (`allow_trust_from_phone =
false`). Untrusted folders then have to be opened at the desk first.

## The terminal layer (every driver)

### Why a terminal at all

An interactive coding agent expects a terminal to draw on and read keys
from. agent-boot is a service and has none. tmux provides one that keeps
running with nobody watching. A person at the desk can later bring it up in
a window (`agent-boot attach`), and closing that window leaves the session
running.

### One tmux server, in a unit of its own

(Tested 2026-11-28 with tmux 3.6. Each session's scope held only the
agent's own processes, and stopping it closed just that window. Changing
`window-size`/`default-size` on the running server crashed tmux, so the
window size is set when the server is created, with `new-session -x -y`.)

All sessions live in **one tmux server** on its own socket,
`$XDG_RUNTIME_DIR/agent-boot-tmux.sock`, run in its own user unit,
`agent-boot-tmux.service`, in the foreground (`tmux -D`), which also keeps
it up with no sessions. agent-boot starts that unit before a launch if the
server isn't answering.

- **A socket path, not a name.** `tmux -L agent-boot` would put the socket
  in `/tmp`, and the daemon's unit has a private `/tmp`: the daemon and a
  person at the desk would each find a different server, or none. The
  user's runtime directory is the same for every process of the user.
- **A transient unit, not a unit file.** agent-boot starts the server with
  `systemd-run --user --unit=agent-boot-tmux`, so there is nothing to
  install. An update never reruns the installer, so a unit file would be
  missing on every machine that updated into the version that needs it.
  The unit belongs to the user's manager either way, so restarting
  agent-boot never touches it.
- **The session is made with its first window**, at its fixed size, and
  disappears with its last. A server with no session waits for the next
  launch.
- **A window whose agent fails stays open** (`remain-on-exit failed`), so the
  runner can read what it printed. One that exits cleanly closes.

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
tmux -S $XDG_RUNTIME_DIR/agent-boot-tmux.sock new-window -d -t agents: -n <name> -c <dir> -- \
  /usr/bin/systemd-run --user --scope --quiet --collect --unit=agent-boot-session-<short-id> -- \
    <the driver's command>
```

- **The tmux window** is the session's terminal.
- **`systemd-run --user --scope`** runs the command in the foreground, so it
  keeps the window as its terminal, but it puts the process tree in its own
  cgroup. It execs the command in its own process, so the window's PID is
  the agent's PID, which is how `Ready` finds the agent's files. Stopping one session is then stopping its scope, which reliably
  takes the agent and every child process it started, without touching the
  tmux server or any other session. `--collect` cleans up the unit after a
  failure.
- **`<short-id>`** is a short random ID the runner assigns. It names the
  scope and is recorded in the started-sessions file, together with the
  driver's session ID once `Ready` returns it.
- **Nothing is passed through a shell.** tmux runs the argument list
  directly. tmux does read an argument ending in `;` as the end of a
  command, even after `--`, so such an argument is refused before tmux sees
  it; validated names and IDs never contain one.

**A launch succeeds** when `Ready` does, within 45 seconds, which covers
answering a trust prompt on a slow start. If it fails, times out, or the
agent exits, the runner captures the window's last lines as the reason,
stops the scope, closes the window and reports the failure. A half-started
session that the phone can't reach is worse than a clear failure.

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
- **At desktop login** (`autostart_attach`),
  `~/.config/autostart/agent-boot-attach.desktop` runs
  `agent-boot attach --new-window`. That opens one terminal showing the
  sessions if any are running, and nothing if none are, so sessions started
  while nobody was logged in are on the screen too. The service writes or
  removes the entry to match the config at every start, rather than the
  installer writing it once, because an update never reruns the installer.
- **The pop-up shows its own session.** It runs `agent-boot attach <id>`
  with the session's short ID, as a transient unit named
  `agent-boot-desk-<id>`.
- `agent-boot attach [name]` is what both of those run, and what a person
  types. It joins the shared server through a **grouped session**
  (`tmux -S … new-session -t agents`, removed when its window closes) and selects that session's window if a name is given. With
  grouped sessions, each window on the screen shows its own session.
  Without them, every attached terminal would follow whichever window was
  selected last.

**The window opens in the desktop's default terminal**, not a terminal
named in the code. It runs through `xdg-terminal-exec`, the freedesktop
standard for "open this command in the user's preferred terminal". It is
also what GNOME's own default-terminal setting points to. On the first
machine it resolves to Ptyxis. Where `xdg-terminal-exec` is missing, the
fallback is Debian's `x-terminal-emulator -e`. `desk_terminal` in the config
overrides both, and `popup_on_launch` can turn the pop-up off.

Tested 2026-11-28: `systemd-run --user --collect -- gnome-terminal --wait --
tmux -L … new-session -t agents …`, started from the user's systemd manager,
opened a window on the GNOME Wayland desktop, attached to its own grouped
session. Then, through the code: a launch from a development config opened
the default terminal through `xdg-terminal-exec` (Ptyxis), attached to the
new session's window in a grouped session of its own, and
`attach --new-window` opened a second one. When the terminal is already
running, it hands the window to that instance and the transient unit ends
at once; otherwise the unit lasts until the terminal closes. Either way the
window belongs to the terminal alone.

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
  starts it (`browser_command`, default `google-chrome`) **with
  `https://claude.ai/chrome` as the page to open**, using
  `systemd-run --user --collect`. Like the pop-up terminal, Chrome then
  belongs to neither agent-boot nor the session, and it keeps running after
  the session ends. It uses the user's normal Chrome profile, because that
  is where the Claude extension is installed and signed in. The page is
  what wakes the extension: without it, the extension often stays
  disconnected after Chrome starts (see "Tested" below).
- **There is no readiness check.** No local signal tells "connected" from
  "not connected" (see "Tested" below), and none is needed: the agent's
  browser tools connect when they are first used. `Ensure` makes sure
  Chrome is running and has opened the page, and that is all.
- **A desktop is required.** Chrome needs a screen to open on, so the
  browser is available only while the user is logged into the desktop
  (`graphical-session.target`, as for the pop-up). If nobody is logged in,
  a launch that asked for the browser **fails with a clear sentence**
  ("Nobody is logged into the desktop on desk, so there's no browser: start
  without it, or log in first"). It does not quietly start without the
  browser, because the person asked for it.
- **Availability is reported** in the inventory, per machine
  (`companions: [{name, available, problem}]`). The phone can then see
  "browser: available", "not logged into the desktop" or "Claude extension
  not set up" before asking. The browser is available when someone is
  logged into the desktop, `browser_command` is found, and the Claude Code
  extension's native host manifest
  (`com.anthropic.claude_code_browser_extension.json`) is in Chrome's or
  Chromium's `NativeMessagingHosts`. Claude Code writes that manifest the
  first time it is used with the browser.
- **A Chrome already running is left alone** for now: "running" means a
  process named `chrome` owned by this user. Whether to wake it as well is
  the first open question below.
- **Chrome runs in a transient unit**, `agent-boot-browser.service`, for as
  long as that Chrome runs.

### Tested (2026-11-28, Claude Code 2.1.332, Chrome on GNOME Wayland)

These were run with the design above, by hand: a tmux server in its own
user unit, each session in a window holding a `systemd-run --user --scope`,
and Chrome started with `systemd-run --user`. Each answer came from asking
the session to open a page with its browser tools.

| Question | What happened |
|---|---|
| Is `--chrome` needed? | **Yes.** Without it, the session has no browser tools at all, because Claude Code's `/chrome` setting is off on this machine. The driver therefore always passes `--chrome` or `--no-chrome` explicitly, so the machine's own setting never decides. |
| Must Chrome be running before Claude starts? | **No.** A session started with `--chrome` while Chrome was closed connected once Chrome was started, with no restart. The order in `Ensure` is kept anyway, because it costs nothing. |
| What actually goes wrong? | **The extension stays disconnected after Chrome starts.** After a restart, `list_connected_browsers` stayed empty for minutes, for an old session and a fresh one alike. Opening `https://claude.ai/chrome` in that Chrome connected it within about 15 seconds. Starting Chrome with that page connected at once, twice in a row. This is very likely the "sometimes it only works if Chrome is already open" problem. |
| Is there a readiness signal? | **No usable one.** Chrome runs a native host (the Claude Desktop app's `chrome-native-host`), and it listens on a socket in `/tmp/claude-mcp-browser-bridge-<user>/`. Both exist **even while the extension is disconnected**, and no `claude --chrome-native-host` process appeared even when it worked. |
| Chrome closed during a session, then reopened? | While closed, browser tools fail with "Browser extension is not connected…". After reopening (and waking the extension), **the same session works again** without a restart. |
| Two sessions, one Chrome? | **Fine.** Both used the browser at the same time, and each got its own tab group. |

## The Claude Code driver

### Launch

The command for a launch of folder `F`, named `N` (default: the folder's
name):

```
claude --remote-control N --permission-mode M --chrome|--no-chrome [-- "<prompt>"]        (in F)
```

The opening prompt, when there is one, is Claude Code's positional
argument, after `--`, so that a prompt beginning with a dash is still a
prompt. The session is an ordinary interactive one that starts by working
on it. (Tested 2026-11-28, Claude Code 2.1.332: a prompt beginning with
`--` and holding a `;` arrived whole, with Remote Control attached.)

`claude --remote-control N` starts an ordinary interactive session that can
also be driven from the Claude app, under the name `N`. This is the whole
point. Remote Control carries the conversation, through the user's own
Claude account, and agent-boot never sees it.

`Ready` looks for the process's `~/.claude/sessions/<pid>.json`. It is ready once that file exists and shows Remote
Control attached (`bridgeSessionId`). The session ID comes from that file.
Two more facts come from testing:

- **The phone gets a link.** `bridgeSessionId` (`session_…`) is the last
  part of the session's claude.ai address,
  `https://claude.ai/code/<bridgeSessionId>`. That is the address Claude
  Code prints as "Continue here, on your phone, or at …". `Started` carries
  it as `url`, so the phone can open the session directly.
- **Match by PID, never by name.** The file's `name` is Claude Code's own
  (`nameSource: "derived"`). In testing, it differed from the name given to
  `--remote-control`.

### Resume

This is the same command with `--resume <session-id>`, run in the session's
recorded `cwd`:

```
claude --remote-control N --permission-mode M --chrome|--no-chrome --resume <session-id> [-- "<prompt>"]
```

A prompt given with a resume is the conversation's next message.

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

**The driver always passes `--permission-mode`**, using
`default_permission_mode` when the request names none. In testing, a
Remote Control session started without the flag came up in **auto mode**,
which is wider than the machine's own default. `claude remote-control
--help` says the same thing: Remote Control turns on auto mode for
sessions unless told otherwise.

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

- **The session's environment.** A session runs with the environment of
  the user's systemd manager at the moment the tmux server started, not a
  login shell's. On the first machine the desktop puts `~/.local/bin` on
  that `PATH`. On a machine nobody has logged into, the manager's `PATH`
  may be the bare default, and an agent there would not find tools a shell
  would. The driver finds `claude` itself in `~/.local/bin` as a fallback,
  but the agent's own commands have no such help. Is
  `systemctl --user import-environment` at install enough, or does a
  session need a `PATH` from the config?

- **Waking an already-running Chrome.** If Chrome is already open,
  `Ensure` can't tell whether its extension is connected. Should it open
  `https://claude.ai/chrome` there too, which costs one extra tab per
  launch, or trust that a Chrome someone is using is awake?
- **Taking over a desk session.** A session running at the desk without
  Remote Control can be listed but not reached from the phone, and resuming
  it is refused while it runs. Is "stop it at the desk, then resume it from
  the phone" an acceptable answer, or should there be a way?
- **`claude remote-control` server mode** (`--spawn same-dir|worktree|session`)
  keeps a long-running process in a folder, from which the Claude app can
  start sessions itself. Should a launch start that instead of a single
  session? It would mean one launch per folder rather than per session.
