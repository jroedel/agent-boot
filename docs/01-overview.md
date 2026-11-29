# 01: Overview

## The one goal

**From a phone, bring a coding agent online on one of my machines, so that I
can give it commands remotely.**

Every feature has to serve that sentence. A feature that serves a different
sentence, however useful, goes in [10 Later](10-later.md) or in another
project.

Claude Code already has the hardest part:
[Remote Control](https://docs.claude.com/en/docs/claude-code) lets the Claude
app on a phone drive a session that runs on a computer. What is missing is
everything before that moment. While I am away from the desk, I can't:

- **see** what is on the machine: which projects, which sessions are
  already running, and which ones I could pick up again;
- **start** a session in a folder;
- **resume** a session from yesterday.

agent-boot fills exactly that gap and then gets out of the way.

## Who uses it

The user is one person who has a few development machines and a phone. They
talk to Claude in the Claude app, which is already connected to
[eumaeus](https://github.com/jroedel/eumaeus) through its MCP connector. The
first machine is the one where `/opt/projects` holds every project. Other
machines configure their own project roots.

## User stories

Stories 1–7 and 9 have to be possible through the tools in
[06](06-mcp-tools.md), with nothing more. Story 8 happens at the machine.

1. **"What can I work on at the desk machine?"** The phone lists the project
   folders, most recently active first.
2. **"Start Claude in sum-app on the desk machine."** A Claude Code session
   starts in that folder under Remote Control and shows up in the Claude app.
   The tool's answer gives the name to look for.
3. **"What's running?"** The phone lists running sessions on every machine:
   folder, title, how long each has been running, and whether it is busy,
   idle or waiting for me.
4. **"Pick up yesterday's session in eumaeus."** The phone lists resumable
   sessions with their title and age, and resumes one under Remote Control.
5. **"Stop the one I started an hour ago."** The phone stops a session that
   agent-boot started.
6. **"Is the laptop even on?"** The phone lists machines, when each was last
   seen, and which version of agent-boot it runs.
7. **"Start Claude in dropin-forms, with a browser."** As story 2, but
   Chrome is opened first (if it isn't already) and the session is started
   so Claude can drive it. This needs someone logged into the desktop.
8. **At the desk.** If I'm logged into the machine when the phone starts a
   session, a terminal window for it pops up on the screen. When I log in
   later, the sessions' terminals open by themselves. I can type in them
   too. This one needs no tool: it happens at the machine
   ([04](04-drivers.md), "Seeing it at the desk").
9. **"Start Claude in the folder I just cloned."** Claude Code hasn't worked
   there before, so the first launch fails and the phone tells me why,
   along with anything worth knowing about the folder (for example, it has
   a `.env` file, or project settings that run commands). If I say I trust
   it, the launch goes through. Nobody trusts a folder for me.

## What it is not (non-goals)

These are things agent-boot will not do. Each was considered, and each would
turn a launcher into something much bigger. In each case, something else
already does the job.

| Not this | Because |
|---|---|
| Relaying the conversation | Remote Control already does that, end to end, through my Claude account. agent-boot never sees a prompt or a reply. |
| Showing transcripts or file contents | Only titles and metadata ever leave the machine ([03](03-inventory.md)). Reading a session means resuming it. |
| Running arbitrary commands | The only actions are launch, resume and stop, each through a driver. A request can't carry a shell command ([07](07-security.md)). |
| Git operations: clone, pull, branch, commit | An agent does those once it is running. agent-boot only finds folders that already exist. |
| Creating projects or folders | Same reason. |
| Cloud or hosted agents | Those don't need a machine to be woken. This tool is for the user's own hardware. |
| A UI of its own | The phone UI is the Claude app, and later perhaps a page on eumaeus. agent-boot has no web pages, only a `/healthz` on loopback. |
| Talking to anything except eumaeus | One server, one contract ([05](05-eumaeus-api.md)). |

## Words used in these docs

- **Machine**: one computer running one agent-boot, enrolled with eumaeus.
- **Root**: a directory agent-boot searches for project folders, such as
  `/opt/projects`.
- **Folder**: a candidate place to start an agent, usually a git repository
  under a root.
- **Driver**: the code that knows one kind of agent. The first and only one
  is `claude-code`.
- **Session**: one conversation of an agent, identified by the agent's own
  session ID. A session is **running** when a process holds it, and
  **resumable** when its history exists on disk and no process holds it.
- **Request**: a launch, resume or stop that the phone queued on eumaeus for
  one machine.

## Order of work

Each milestone is one or more pull requests, and each merge to `main` is a
release ([08](08-install-update-and-releases.md)).

1. **Docs** (this). The proposal issue is filed on eumaeus once the docs
   are agreed.
2. **Skeleton and push to deploy**: the binary, `version`, the config file,
   the systemd user unit, the release workflow, self-update with probation
   and rollback, and the e2e test against a fake GitHub. This goes first, so
   every later change reaches the machine without anyone at the keyboard.
3. **Inventory, locally**: `agent-boot inventory` prints the folders and
   sessions it would report, as JSON. It needs no eumaeus.
4. **The Claude Code driver, locally**: `agent-boot launch <folder>`,
   `resume <id>` and `stop <id>`, run from a terminal.
5. **Eumaeus client**: enrollment, heartbeat, inventory upload, and the
   request loop, built against a fake eumaeus that follows the proposal.
   It is rebased onto whatever eumaeus actually builds.
6. **End to end from the phone**, once eumaeus serves the tools.

Milestones 2 to 4 depend on nobody else, so building our side doesn't wait
for eumaeus.

**Where it stands (2026-11-29):** milestones 1 to 5 are built and released
as v0.1.0, with the desk pop-up, the browser companion and the opening
prompt besides. The client was tested end to end against eumaeus's own
Workbench code on loopback. Milestone 6 waits on eumaeus serving Workbench
in production and on a person enrolling the machine.

## Open questions

- *Settled (2026-11-29):* the first release needed one machine, not two.
  v0.1.0 is "usable at the desk" on one machine; phone control is v0.2.
- Should "running" also include sessions started at the desk without Remote
  Control? They can be listed, but not taken over from the phone
  ([04](04-drivers.md), Open questions).
