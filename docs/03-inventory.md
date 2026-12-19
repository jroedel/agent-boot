# 03: Inventory

The inventory is everything agent-boot tells eumaeus about this machine: the
folders worth starting an agent in, and the sessions that are running or can
be resumed. It exists so the phone can answer "what's here?" without asking
the machine anything in real time.

## Folders

### Where to look

`roots` in the config is a list of directories. On the first machine it is
`["/opt/projects"]`. Another machine might have
`["~/code", "~/work/clients"]`. There is no default: a machine that hasn't
said where its projects are reports none, rather than searching the whole
home directory.

### What counts as a folder

1. **A git repository.** A directory containing `.git`, as a directory (a
   normal repository) or as a file (a worktree or a submodule checkout). Once
   one is found, the search **does not descend into it**, so vendored or
   nested repositories don't show up as projects of their own.
2. **A directory with Claude Code history.** If a session's recorded `cwd`
   is under a root but not inside a git repository, that directory is a
   folder too. Someone has already worked there with an agent, which is the
   best evidence the place is worth listing.

Nothing else counts. There is no "has a `go.mod`" or "has a
`package.json`": either of those without git and without history is a guess.

### Searching

- The search goes at most `max_depth` levels below each root (default 3).
- It skips hidden directories, `node_modules`, `vendor`, and anything in
  `exclude` (a list of globs).
- `include` lists paths that are always folders, even if they would
  otherwise be skipped.
- It never follows symlinks out of a root.

The search runs at start, then every five minutes, after every request,
and when a session starts or ends. It is cheap. On the first machine (38
folders, 41 sessions), a scan takes under two seconds and makes a 35 KB
snapshot: one `stat` per directory, plus one `git log -1` for each
repository found.

**A session started or closed at the desk is noticed within seconds.**
While eumaeus is on, each request poll (about every 5 seconds) also lists
the running sessions, and nothing else: for Claude Code, one read of each
`~/.claude/sessions/<pid>.json` and of its process's `/proc` entry, with no
walk and no git. When that list differs from the one the last scan found, a
full scan runs and the inventory is sent. The reason is a session closed at
the desk, often to restart it with new settings: the phone can resume it a
few seconds later instead of up to six minutes later, which is what waiting
for the next scan and then the next heartbeat used to cost. A session's
status (idle, busy, waiting) is not watched this way. It changes all the
time, and following it would send the inventory every few seconds; it is
brought up to date by the scan every five minutes.

### What is reported per folder

| Field | Source | Why |
|---|---|---|
| `path` | absolute path | the identity; what a launch names |
| `name` | path relative to its root, such as `sum-app` or `clients/acme` | what a person says on the phone |
| `root` | the root it was found under | grouping on a machine with several |
| `git` | true/false | |
| `branch` | `git rev-parse --abbrev-ref HEAD` | "which branch is it on?" without starting anything |
| `last_commit_at` | `git log -1 --format=%cI` | |
| `last_session_at` | newest session timestamp in this folder | |
| `last_activity_at` | the later of the two, or, with neither, when the folder's directory last changed | **the sort key**: the phone's list is "most recently touched first". Eumaeus requires it for every folder. |
| `running` / `resumable` | counts of this folder's sessions | |
| `trust` | per driver: `trusted`, `not_trusted` or `not_applicable` | whether the agent will start here without asking, so the phone can ask *me* first |
| `flags` | the safety checks below | what to know before letting an agent loose here |

Not reported: whether the working tree is dirty, remotes, authors, commit
messages, or any file contents. "Is it dirty?" was considered and left out.
It costs a `git status` on every repository on every scan, and the question
it answers is one the agent can answer once it is running.

### Safety checks

Each folder carries a short list of **flags**: things worth knowing before
an agent starts there. Each flag has the same shape whichever check raised
it:

```json
{ "code": "agent_config_runs_code", "source": "claude-code", "severity": "warn",
  "message": ".claude/settings.json defines hooks that run commands when a session starts" }
```

`source` is `folder` for a check that knows nothing about agents, or a
driver's name for one that does. `severity` is `info` or `warn`. A flag
never blocks anything by itself. It is shown on the phone when it matters,
which is mostly when trust is being asked for ([04](04-drivers.md), "Folder
trust").

**The first checks are deliberately few:**

| Code | Source | Raised when |
|---|---|---|
| `not_trusted` | driver | The agent hasn't been told to trust this folder, so a session would stop at its trust prompt. Claude Code: `projects[<path>].hasTrustDialogAccepted` in `~/.claude.json`, read only. |
| `agent_config_runs_code` | driver | The folder has agent configuration that runs commands or starts servers when a session starts. This is the reason trust prompts exist. Claude Code: `hooks` in `.claude/settings.json` or `.claude/settings.local.json`, or servers in `.mcp.json`. |
| `secrets_present` | folder | Files that commonly hold secrets sit in the folder's top two levels and are not ignored by git: `.env*`, `secrets.env`, `*.pem`, `*.key`, `id_rsa*`. The agent will be able to read them. Only the count and file names are reported, never contents. |

More checks are welcome later ([10](10-later.md)). Each one has to be cheap
enough to run on every scan, and specific enough that a flag means
something. A list that is always full of warnings gets ignored.

## Sessions (Claude Code driver)

Each driver reports its own sessions. For Claude Code, the facts come from
Claude Code's own files and CLI, which are **not a documented interface**.
So all of this lives in one package (`business/domain/driver/claudecode`),
with tests against recorded fixtures. A change in Claude Code should break
exactly one package's tests, loudly.

### Running

The source is `~/.claude/sessions/<pid>.json`, which every running session
keeps up to date. It holds `status` (idle, busy or waiting), `startedAt`,
`updatedAt`, `cwd`, and whether Remote Control is attached
(`bridgeSessionId`). Before trusting a file, agent-boot checks that its
`pid` is alive and that `procStart` matches field 22 of `/proc/<pid>/stat`,
the process's start time, so a PID reused after a crash or a reboot isn't
reported as a session. The title and branch come from the session's
transcript.

`claude agents --json` was the first idea and was left out when it was
built. It carries neither the status nor Remote Control, and calling it
starts a Node process on every scan; the files carry both and cost a read.

### Resumable

The source is `~/.claude/projects/<encoded cwd>/<sessionId>.jsonl`. The
directory name is the cwd with `/` replaced by `-`, which can't be reversed
reliably, so **the cwd is read from inside the file** and never decoded from
the name.

From each file, agent-boot reads:
- `cwd` and `gitBranch` from message lines;
- the title from the newest `custom-title` (`customTitle`) line, or failing
  that the newest `ai-title` (`aiTitle`) line;
- the last activity time, which is the file's modification time (line
  timestamps are not reliably in order).

A session is resumable when its file exists, no running process holds it,
and its last activity is within `resumable_max_age` (default 14 days).

**The window is a limit, not only a filter for the list.** People discuss
sensitive things with agents. A closed session older than the window is not
in the inventory, so neither its title nor its ID leaves the machine, and
eumaeus forgets it at the next inventory, which replaces the last one
whole. It can't be resumed through agent-boot either, from the phone or
with `agent-boot resume` at the desk, because a resume looks the session up
through the same window. Claude Code itself can still resume it at the
desk. Running sessions are always listed, whatever their age. A machine can
shorten the window, or lengthen it, with `resumable_max_age` ("7d", "48h").
Sub-agent transcripts (`<sessionId>/subagents/`) are not sessions and are
never listed.

Large transcripts are not read in full. The fields needed are found by
reading the first few lines (for `cwd` and branch) and the last ~64 KiB (for
the newest title), because Claude Code appends title lines again over the
life of a session.

### What is reported per session

| Field | Example |
|---|---|
| `driver` | `claude-code` |
| `session_id` | Claude's UUID |
| `folder` | the cwd, matched to a folder above |
| `title` | "Fix flaky poll test" |
| `branch` | `main` |
| `state` | `running` or `resumable` |
| `status` | `idle`, `busy` or `waiting`; running sessions only. Claude Code's own `shell` (running a command) is reported as `busy`, and a status eumaeus doesn't know is left out rather than sent. |
| `remote_control` | true if the phone can already drive it |
| `started_by_agent_boot` | true if this agent-boot started it, and so may stop it |
| `started_at`, `last_activity_at` | RFC 3339 with offset; ages are computed from these on the phone side |

### What never leaves the machine

**No prompt, reply, tool call, file content, or transcript line is ever
sent.** Titles are the one piece of conversation-derived text that is
reported. They are short, and they are the minimum that makes "pick up
yesterday's session" possible. A machine can turn them off
(`send_titles = false`), and the phone then sees the folder, branch and age
only. Either way, only sessions inside `resumable_max_age` (14 days unless
set) are reported at all.

## Sending it

The whole inventory is one JSON document: machine facts, drivers (with the
companions each can use), the companions enabled on the machine and whether
each can be had now ([04](04-drivers.md), "Companions"), roots, folders and
sessions. It is sent with a `PUT`, replacing the previous one
([05](05-eumaeus-api.md)). Even a large machine has hundreds of rows, a few
tens of KiB, so deltas would save nothing worth their complexity.

Its shape is eumaeus's `Inventory` ([the contract](openapi-workbench.yaml)):
`agent_boot_version`, `os`, `arch` and `send_titles` at the top, each driver
as one flat object (`name`, `version`, `logged_in`, `permission_modes`,
`default_permission_mode`, `companions`, `opening_prompt`), and each
companion as `name`, `available` and `reason`. `agent-boot inventory` prints
exactly what is sent. A few fields are agent-boot's own (`machine_name`,
`installed`, `can_resume`, `problem`, `omitted`, `generated_at`, `hash`), and
eumaeus ignores them, as it ignores any field it doesn't know, so new fields
can be sent before eumaeus reads them. An empty list goes as `[]`, never
`null`.

**Eumaeus refuses an inventory over its limits, whole**, so the snapshot is
built to fit them:
- **256 KiB** (413 above it): the oldest resumable sessions are dropped
  first, then the least recently active folders without sessions, and the
  daemon logs what it left out;
- **2,000 sessions and 2,000 folders**, trimmed the same way;
- **16 flags a folder**, keeping warnings before notes;
- **512 bytes of free text** (a title, a branch, a flag's message, a
  companion's reason), cut on a character boundary with an ellipsis.

| When | Why |
|---|---|
| The snapshot's hash changed | something new to say |
| 15 minutes since the last send | so "nothing changed" can be told apart from "gone quiet" |
| Right after any request | so the phone sees a new session without waiting for a scan |
| A session started or ended | so a session closed at the desk can be resumed from the phone at once |

## Open questions

- *Settled (2026-11-29):* `resumable_max_age` defaults to 14 days, as a
  limit on what can be seen and resumed from the phone. Should there also be
  a per-folder cap (for example the 10 newest)?
- Should a folder with no git repository and no history ever be listable,
  for example a fresh directory created by hand?
- Background sessions (`claude --bg`) may not write a `sessions/<pid>.json`
  file. If they don't, one shows as resumable while it runs. agent-boot
  starts sessions in tmux, not with `--bg`, so this only affects sessions
  started that way by hand.
