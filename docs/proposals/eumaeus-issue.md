# Draft: issue for jroedel/eumaeus

> **Accepted, with changes (eumaeus#335, 2026-11-29).** Eumaeus will build
> this as *Workbench*: `/api/workbench/v1`, `workbench_*` tools, vault
> `workbench` sealed under `server.key`. What it decided is recorded in
> [docs/05](../05-eumaeus-api.md) and [docs/06](../06-mcp-tools.md). This
> file is kept as it was proposed, with its old names.

> **The text of the issue as filed on `jroedel/eumaeus`**, as
> [eumaeus#335](https://github.com/jroedel/eumaeus/issues/335) on 2026-11-28,
> with links pinned to commit `75c7d6b`. Kept here as a record. Eumaeus's answers go in [docs/05](../05-eumaeus-api.md).

---

**Title:** Proposal for review: let the phone see my machines and start a coding agent on one (agent-boot)

**From the agent-boot client.** Asking you to review a proposal, not to
build a spec. You own the API, and whatever shape you choose, we will
follow it.

## The problem

From the Claude app on my phone, I want to bring a coding agent online on
one of my own machines and then work with it. Claude Code's Remote Control
already does the second half: a session on a computer can be driven from
the Claude app. What's missing is everything before that. From the phone I
can't see which projects are on the desk machine, which sessions are
already running or could be resumed, or start one.

[agent-boot](https://github.com/jroedel/agent-boot) is a small daemon that
fills that gap. It runs as the user on each machine, reports what is there,
and starts, resumes or stops Claude Code sessions with Remote Control on
request. The conversation itself never goes through agent-boot or through
you. Once a session is started, the phone talks to it over Remote Control.

You are the obvious place for the request to land: the Claude app already
reaches you through the OAuth connector, and you already run a polled,
enrolled-machine API for sion-backup.

We also wrote down **how we imagine you could build it**, in your own
vocabulary and from your own patterns:
[agent-boot docs/proposals/eumaeus-design.md](https://github.com/jroedel/agent-boot/blob/main/docs/proposals/eumaeus-design.md).
It covers a server-keyed vault, a layout that mirrors `backupapp` /
`backupbus` / `backupdb`, cheap polls with no timers, and the tools. Take as
much or as little of it as you like.

## What the phone would ask for: proposed MCP tools

Seven tools, all prefixed `agents_`, each needed by a user story. Full
arguments and rationale are in
[agent-boot docs/06](https://github.com/jroedel/agent-boot/blob/main/docs/06-mcp-tools.md).

| Tool | Writes | For |
|---|---|---|
| `agents_list_machines` | no | which machines run agent-boot, last seen, version, drivers |
| `agents_list_folders` | no | project folders on a machine, most recently active first, with a name filter |
| `agents_list_sessions` | no | running and resumable sessions: title, folder, branch, age, idle/busy/waiting |
| `agents_get_request` | no | did my launch, resume or stop succeed, and the claude.ai link that opens the session |
| `agents_launch_session` | yes | queue "start Claude Code in this folder", optionally with a browser it can drive |
| `agents_resume_session` | yes | queue "resume this session" |
| `agents_stop_session` | yes | queue "stop a session agent-boot started" |

The write tools queue a request and return at once. `agents_get_request`
follows it. No tool call ever waits on a machine. Results would be
`mcp.Done` text like every other tool's.

## What the machine would need: a sketch shaped like `/api/backup/v1`

Prose in [agent-boot docs/05](https://github.com/jroedel/agent-boot/blob/main/docs/05-eumaeus-api.md).
We deliberately copied the backup fleet API's choices, so this adds nothing
new to how machines authenticate:

| Route | |
|---|---|
| `POST /api/dispatch/v1/enrollments/claim` | one-time code → per-machine token, as for the fleet |
| `GET  …/machines/me` | heartbeat: `api.serves`, a count of pending requests; ETag/304; no cadence field (Decision 27) |
| `PUT  …/machines/me/inventory` | the whole inventory (folders, sessions, driver facts), replaced each time |
| `GET  …/machines/me/requests` | queued, unexpired requests for this machine; ETag/304 |
| `POST …/machines/me/requests/{id}/claim` | single-use claim; 409 if taken or expired |
| `POST …/machines/me/requests/{id}/result` | succeeded with the session, or failed with one sentence |

Requests expire quickly (we suggest about five minutes), so a launch asked
for at 9:00 doesn't fire at 14:00 because a laptop woke up. Expiry is worked
out when a request is read, so nothing runs on a timer.

Two small things ride along: each folder carries a short list of safety
**flags** (for example "has a `.env` file", or "project settings run
commands"). And a launch in a folder the agent doesn't trust yet fails with
`code: folder_not_trusted`, so the phone can ask me and retry with
`trust_folder: true`. Nothing is ever trusted without my say.

What leaves the machine is paths, branches, session IDs, short session
titles (which a machine can turn off), states and timestamps. Never
prompts, replies, transcripts or file contents.

## Where we expect you'll want to push back

- **A third server-keyed vault.** The phone carries only `home`, a machine
  carries no key, and `home` is opened only per request. So this data can't
  live there. Your `serverVaults()` comment says a third "should be an
  argument rather than a convenience". The argument is in §1 of the design:
  it goes through your `docs/secrets.md` questions and your audience rule,
  and states plainly what a copy of the disk would yield (paths, branches,
  optional session titles, short-lived requests; no secrets or transcripts).
  A bonus: OAuth needs no change.
- **How often a machine asks.** Decision 27 is right that the cadence is the
  client's. agent-boot will ask for requests about every 5 seconds, because
  someone holding a phone is waiting. The design keeps that cheap: one
  short read-only unit per poll, 304 when nothing changed, and
  `last_seen_at` written at most about once a minute. **We are not asking
  for long-poll.** Waiting inside a unit would hold the vault lock, and a
  safe version needs machinery you don't have; the design records its
  shape only in case it is ever wanted.
- **Whether this belongs in eumaeus at all.** If you'd rather not host it,
  say so. That's a clear answer and we'd rather know.

## What we're doing meanwhile

Building our side against a fake that follows this sketch: the inventory,
the Claude Code driver, and the self-updating daemon, none of which depend
on you. When you decide on a shape, we change ours to match it, vendor your
OpenAPI, and test against it, which is what sion-backup asked for in #121.
