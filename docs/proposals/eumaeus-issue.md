# Draft: issue for jroedel/eumaeus

> **Not posted yet.** This is the text to file as an issue on
> `jroedel/eumaeus` once the docs here are agreed. Edit it here, by pull
> request, until then. After it is posted, link the issue at the top of
> [docs/05](../05-eumaeus-api.md) and record eumaeus's answers there.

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

## What the phone would ask for: proposed MCP tools

Seven tools, all prefixed `agents_`, each needed by a user story. Full
arguments and rationale are in
[agent-boot docs/06](https://github.com/jroedel/agent-boot/blob/main/docs/06-mcp-tools.md).

| Tool | Writes | For |
|---|---|---|
| `agents_list_machines` | no | which machines run agent-boot, last seen, version, drivers |
| `agents_list_folders` | no | project folders on a machine, most recently active first, with a name filter |
| `agents_list_sessions` | no | running and resumable sessions: title, folder, branch, age, idle/busy/waiting |
| `agents_get_request` | no | did my launch, resume or stop succeed, and what name to look for in the Claude app |
| `agents_launch_session` | yes | queue "start Claude Code in this folder", optionally with a browser it can drive |
| `agents_resume_session` | yes | queue "resume this session" |
| `agents_stop_session` | yes | queue "stop a session agent-boot started" |

The write tools queue a request and return at once. `agents_get_request`
follows it. No tool call ever waits on a machine.

## What the machine would need: a sketch shaped like `/api/backup/v1`

Prose in [agent-boot docs/05](https://github.com/jroedel/agent-boot/blob/main/docs/05-eumaeus-api.md).
We deliberately copied the backup fleet API's choices, so this adds nothing
new to how machines authenticate or poll:

| Route | |
|---|---|
| `POST /api/agents/v1/enrollments/claim` | one-time code → per-machine token, as for the fleet |
| `GET  …/machines/me` | heartbeat: `poll_after_seconds`, `api.serves`, a count of pending requests; ETag/304 |
| `PUT  …/machines/me/inventory` | the whole inventory (folders, sessions, driver facts), replaced each time |
| `GET  …/machines/me/requests` | queued requests for this machine |
| `POST …/machines/me/requests/{id}/claim` | single-use claim; 409 if taken or expired |
| `POST …/machines/me/requests/{id}/result` | succeeded with the session, or failed with one sentence |

Requests expire quickly (we suggest about five minutes), so a launch asked
for at 9:00 doesn't fire at 14:00 because a laptop woke up.

Two small things ride along: each folder carries a short list of safety
**flags** (for example "has a `.env` file", or "project settings run
commands"). And a launch in a folder the agent doesn't trust yet fails with
`code: folder_not_trusted`, so the phone can ask me and retry with
`trust_folder: true`. Nothing is ever trusted without my say.

What leaves the machine is paths, branches, session IDs, short session
titles (which a machine can turn off), states and timestamps. Never
prompts, replies, transcripts or file contents.

## Where we expect you'll want to push back

- **Pickup latency.** A person holding a phone won't wait a fleet-length
  poll interval. We'd suggest, in order: an optional `wait=N` long-poll on
  the requests route (an ordinary request that you answer late, with no new
  transport); or a short `poll_after_seconds` handed out only while a
  request is pending. Either fits "no SSE, no push". We'll follow
  `api.serves`.
- **Which vault.** The Claude app's OAuth tokens carry `home` and nothing
  else (`docs/oauth-and-the-home-vault.md`). Machines, inventories and
  requests would have to be reachable from there, or need the argument that
  document asks for. We have no opinion on how, only that the phone needs
  to reach them.
- **Whether this belongs in eumaeus at all.** If you'd rather not host it,
  say so. That's a clear answer and we'd rather know.

## What we're doing meanwhile

Building our side against a fake that follows this sketch: the inventory,
the Claude Code driver, and the self-updating daemon, none of which depend
on you. When you decide on a shape, we change ours to match it, vendor your
OpenAPI, and test against it.
