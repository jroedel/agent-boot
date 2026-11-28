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

The search runs at start, then every few minutes, and after every request.
On sixty repositories it is cheap: one `stat` per directory, plus
`git log -1` for each repository found.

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
| `last_activity_at` | the later of the two | **the sort key**: the phone's list is "most recently touched first" |
| `running` / `resumable` | counts of this folder's sessions | |

Not reported: whether the working tree is dirty, remotes, authors, commit
messages, or any file contents. "Is it dirty?" was considered and left out.
It costs a `git status` on every repository on every scan, and the question
it answers is one the agent can answer once it is running.

## Sessions (Claude Code driver)

Each driver reports its own sessions. For Claude Code, the facts come from
Claude Code's own files and CLI, which are **not a documented interface**.
So all of this lives in one package (`business/domain/driver/claudecode`),
with tests against recorded fixtures. A change in Claude Code should break
exactly one package's tests, loudly.

### Running

The first source is `claude agents --json`, which works without a terminal.
For each active session it gives `sessionId`, `cwd`, `name`, `kind`
(interactive or background), `startedAt`, and a status or state.

The fallback is `~/.claude/sessions/<pid>.json`, used when the CLI call
fails or is missing fields. It holds `status` (idle, busy or waiting),
`startedAt`, `updatedAt`, `cwd`, `name`, and whether Remote Control is
attached (`bridgeSessionId`). Before trusting a file, agent-boot checks that
its `pid` is alive and that `procStart` matches, so a PID reused after a
reboot isn't reported as a session.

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
and its last activity is within `resumable_max_age` (default 30 days).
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
| `status` | `idle`, `busy` or `waiting`; running sessions only |
| `remote_control` | true if the phone can already drive it |
| `started_by_agent_boot` | true if this agent-boot started it, and so may stop it |
| `started_at`, `last_activity_at` | RFC 3339 with offset; ages are computed from these on the phone side |

### What never leaves the machine

**No prompt, reply, tool call, file content, or transcript line is ever
sent.** Titles are the one piece of conversation-derived text that is
reported. They are short, and they are the minimum that makes "pick up
yesterday's session" possible. A machine can turn them off
(`send_titles = false`), and the phone then sees the folder, branch and age
only.

## Sending it

The whole inventory is one JSON document: machine facts, drivers, roots,
folders and sessions. It is sent with a `PUT`, replacing the previous one
([05](05-eumaeus-api.md)). Even a large machine has hundreds of rows, a few
tens of KiB, so deltas would save nothing worth their complexity.

| When | Why |
|---|---|
| The snapshot's hash changed | something new to say |
| 15 minutes since the last send | so "nothing changed" can be told apart from "gone quiet" |
| Right after any request | so the phone sees a new session without waiting for a scan |

## Open questions

- Is 30 days the right default for `resumable_max_age`, and should there be a
  per-folder cap (for example the 10 newest) as well?
- Should a folder with no git repository and no history ever be listable,
  for example a fresh directory created by hand?
- Is `claude agents --json` stable enough to be the first source, or should
  the `sessions/<pid>.json` files come first because they carry `status` and
  `bridgeSessionId`?
