# 05: The eumaeus API

**Eumaeus is the source of truth for this API.** This document is
agent-boot's view of it. It was proposed in
[eumaeus#335](https://github.com/jroedel/eumaeus/issues/335)
([text](proposals/eumaeus-issue.md)), and **eumaeus accepted it on
2026-11-29**, under the name **Workbench**, with the changes recorded below.
When this document and eumaeus disagree, eumaeus is right and this document
is corrected.

**The contract itself is eumaeus's `docs/openapi-workbench.yaml`, vendored
here unchanged as [`openapi-workbench.yaml`](openapi-workbench.yaml)**
(eumaeus commit `705699a`, 2026-11-29, which includes the opening prompt).
It is the reference; the tables below are a reading of it. A test fails
when the client calls, or the fake eumaeus in `eumaeustest` serves, a route
the vendored file doesn't list. `make api-diff` compares the vendored copy
with `../eumaeus`, so a change there is noticed and taken by pull request.

## What eumaeus decided (eumaeus#335, 2026-11-29)

- **Names.** The function is *Workbench*: vault `workbench`, REST
  `/api/workbench/v1`, MCP tools `workbench_*` ([06](06-mcp-tools.md)),
  owner page `/workbench/`. The code lives in its own app, `workbenchapp`.
- **The vault.** A third server-keyed vault, as argued in
  [the design](proposals/eumaeus-design.md) §1, but sealed under the
  existing `server.key` rather than a key of its own. That makes no
  difference to the API.
- **The API is accepted as drawn**: claim, `machines/me` with ETag and no
  cadence field, inventory PUT, request poll with ETag, single-use claim
  (409), result. The specifics:
  - **Request ids are ULIDs.** The client treats them as opaque strings.
  - **Requests expire after 5 minutes**, worked out when read. A claimed
    request with no result after a few minutes reads as failed ("the
    computer stopped answering").
  - **`last_seen_at` is written at most once a minute.** A 5-second poll is
    a read-only unit, answered 304.
  - **The inventory is capped at 256 KiB.** A larger body gets **413**.
    Eumaeus validates it and keeps its own form of it. **Fields it doesn't
    know are ignored, not refused**, so agent-boot may add fields ahead of
    eumaeus.
  - **Finished requests are kept 7 days.**
  - **Computers are retired, not revoked.** A retired computer's token gets
    401, which is final. Its name can be enrolled again with a new code.
- **Nothing is queued for a computer not seen in the last 2 minutes.** The
  request poll every 5 seconds keeps agent-boot well inside that.
- **Eumaeus's owner page can start, resume and stop sessions too**,
  queueing the same requests the tools do. So a request's `created_by` may
  be a credential label or "Workbench page". To agent-boot, a request is a
  request.
- **There is no long-poll.**
- **The contract** is `docs/openapi-workbench.yaml` in eumaeus, checked
  there by `make api-check` and a route-diff test, and vendored here.

Eumaeus's order of work: the decision doc and the contract; the vault, the
store and the machine API; the pages (enroll, list, retire); the MCP tools;
starting sessions from the page. Until each piece lands, agent-boot builds
against a fake that follows this document.

## Why it looks like the backup fleet API

Eumaeus already has one API for daemons on the user's machines:
`/api/backup/v1`, used by sion-backup (eumaeus `docs/backup-fleet.md`,
`docs/openapi.yaml`). Proposing the same shape means proposing nothing new
about how eumaeus authenticates machines or is polled by them:

- **Enrollment by a one-time code**, minted by the admin in eumaeus and
  traded for a per-machine bearer token.
- **Outbound polling only.** Eumaeus never connects to a machine, and has no
  push or streaming. Its docs list those as deliberately not built, and this
  proposal doesn't ask for them.
- **`GET /machines/me` is the heartbeat.** It supports ETag/304, and lists in
  `api.serves` which routes this deployment answers, so the client never
  infers a feature from an error status.
- **The cadence is the client's.** Eumaeus holds no opinion about when a
  client asks it anything (its Decision 27, in
  `docs/fleet-admin-decisions.md`; `poll_after_seconds` was withdrawn in
  eumaeus#174). The server owes an answer that is "correct, cheap and atomic
  whenever it is asked for", and agent-boot chooses when to ask.
- **A retired computer's token gets 401**, which is terminal: the client
  stops and says so.
- **Errors** are `{"error": "<one sentence>", "field": "<optional>"}`.
- **Timestamps** are RFC 3339 with an offset.

## The routes

All routes are under `/api/workbench/v1`. This table is a reading of the
vendored [`openapi-workbench.yaml`](openapi-workbench.yaml), which is the
reference.

| Route | Auth | What it does |
|---|---|---|
| `POST /enrollments/claim` | none (single-use code, rate limited) | Trades an enrollment code for `{machine_id, token}`. Repeat claims get 409. |
| `GET /machines/me` | machine token | Heartbeat. Returns machine name, `api.serves`, and `pending_requests` (a count). Supports ETag/304. |
| `PUT /machines/me/inventory` | machine token | Replaces this machine's inventory ([03](03-inventory.md)) with the body. Idempotent. At most 256 KiB (413 above). Unknown fields are ignored. |
| `GET /machines/me/requests` | machine token | Requests queued for this machine, not yet claimed and not expired. Supports ETag/304, so an empty answer costs almost nothing. |
| `POST /machines/me/requests/{id}/claim` | machine token | Claims a request. Single-use: a second claim, or a claim after the request expired, gets 409. |
| `POST /machines/me/requests/{id}/result` | machine token | Reports `succeeded` or `failed`, with the result or the one-sentence error. |

### A request

```json
{
  "id": "01JD…",               // a ULID; opaque
  "kind": "launch",            // launch | resume | stop
  "driver": "claude-code",
  "folder": "/opt/projects/sum-app",       // launch
  "session_id": null,                      // resume, stop
  "name": "sum-app",                       // optional
  "permission_mode": null,                 // optional
  "companions": ["browser"],               // optional
  "trust_folder": false,                   // true only after the user explicitly said so
  "created_at": "2026-11-28T16:40:00-05:00",
  "expires_at": "2026-11-28T16:45:00-05:00"
}
```

**An opening prompt** ([eumaeus#343](https://github.com/jroedel/eumaeus/issues/343),
built in eumaeus#344): a launch or resume may carry `"prompt"`, the
session's first (or next) message, up to 8192 bytes. Eumaeus:
- sends it **only in the answer to the claim**, never in the request list,
  and clears it in the same unit that records the claim, so it is sent once;
- refuses it on a stop, over 8192 bytes (never cut short), and for a machine
  whose driver doesn't report `"opening_prompt": true`, before queueing.

agent-boot hands it to the runner as a request from the phone, so
`allow_opening_prompt` and the checks in [07](07-security.md) ("An opening
prompt") apply. It is never logged: the log says `opening_prompt=true`, and
a request prints and logs itself without its prompt even by mistake.

### A result

```json
{ "status": "succeeded",
  "session": { "session_id": "…", "name": "sum-app", "remote_control": true,
               "url": "https://claude.ai/code/session_…",
               "started_at": "…", "attach": "agent-boot attach sum-app" } }
```

```json
{ "status": "failed", "error": "Claude Code isn't logged in on desk: run `claude` there once." }
```

A failure the phone can act on also carries a machine-readable `code`. The
first is `folder_not_trusted`, which comes with the folder's flags, so the
phone can ask me and send the launch again with `trust_folder: true`
([04](04-drivers.md), "Folder trust"):

```json
{ "status": "failed", "code": "folder_not_trusted",
  "error": "dropin-forms isn't trusted by Claude Code on desk yet.",
  "flags": [ { "code": "secrets_present", "source": "folder", "severity": "warn",
               "message": "2 files that usually hold secrets: .env, deploy/secrets.env" } ] }
```

## The life of a request

```
queued ──claim──▶ claimed ──result──▶ succeeded | failed
   │                  │
   └── expires_at ──▶ expired      (5 minutes; a machine never claims an expired request)
                      └── no result within a few minutes of claim ▶ failed ("the computer stopped answering")
```

**A request expires** after 5 minutes. A launch asked for at 9:00 from a
phone must not fire at 14:00 because the laptop happened to wake up. A
machine that comes back after that finds nothing to do, and the phone was
already told "the computer didn't pick it up".

**The phone asks eumaeus, not the machine.** `workbench_get_request`
([06](06-mcp-tools.md)) waits on eumaeus for up to 20 seconds for the
request to finish, so the phone never waits on a connection to the machine.

## How fast a phone request is picked up

Someone holding a phone and waiting for "started" can't wait minutes. So
**agent-boot asks `GET …/requests` about every 5 seconds**, and the
heartbeat and inventory at their own slower pace ([02](02-architecture.md)).
The cadence is ours to choose (eumaeus's Decision 27), and it stays cheap
there:
- each poll is one short, read-only unit, answered with 304 when nothing
  changed;
- `last_seen_at` is written at most once a minute.

Pickup then takes at most about 5 seconds. Eumaeus decided against
long-poll.

## Errors and backoff

| Response | Client does |
|---|---|
| 401 | Stops polling and logs "eumaeus refused this machine's token… enroll it again with a new code". The unit stays up. It looks for a new token every minute, so `agent-boot enroll` brings it back without a restart; the refused token is never tried again. |
| 400 or 413 on inventory | Logs it as a bug, naming eumaeus's `field`, and keeps polling for requests. The same inventory isn't sent again until it changes or 15 minutes pass. The limits in [03](03-inventory.md) should keep this from happening. |
| 409 or 404 on claim | Another claim won, the request expired, or it isn't this machine's; drops it silently |
| A failed result post | Tried again three more times over a few seconds, because someone is waiting. A 409 there means eumaeus already told the phone the computer stopped answering. |
| Anything else that isn't a success (429, 5xx, a 403 or 404 on a listed route, the network) | Exponential backoff with jitter, from 10 seconds doubling to at most 5 minutes; one warning when it starts, one line when eumaeus answers again. A 404 on a listed route is a contract mismatch, and hammering it every 5 seconds would help nobody. |

A request is judged expired by **eumaeus's clock**, which the heartbeat
carries as `server_time`, so a machine whose clock runs fast doesn't drop
every request. An expired request is never claimed.

## What building against the real server found (2026-11-29)

The client was run end to end against eumaeus's own machine API (its
`workbenchapp` and `workbenchbus`, over a real vault, on loopback): enroll,
heartbeat, inventory, a launch carrying an opening prompt that the agent
answered, and a stop. That found what the first reading of the contract
had missed, each now fixed and checked by the fake as well:
- **Every driver needs `logged_in`.** It comes from `claude auth status
  --json`, which is Claude Code's own answer; only its `loggedIn` field is
  read ([04](04-drivers.md)).
- **A companion's sentence is `reason`**, not `problem`.
- **An empty list is `[]`, never `null`**, or the whole inventory is refused.
- **A session's `status` is `idle`, `busy` or `waiting` only.** Claude Code
  also writes `shell`, which is reported as `busy`.
- **Free text is capped**: 512 bytes for a title, branch, flag message or
  companion reason, and counts of 2,000 folders, 2,000 sessions and 16 flags
  per folder ([03](03-inventory.md)).
- **Eumaeus checks a launch against the machine's last inventory before
  queueing it**: a folder it hasn't been told about, or one that isn't
  trusted and wasn't sent with `trust_folder`, is refused on the phone. A
  folder made a moment ago can be launched from the phone after the next
  scan, within 5 minutes.

## Open questions

All the questions this document put to eumaeus are answered above. What is
left is ours:

- A folder created on the machine can't be launched from the phone until
  the next scan, up to 5 minutes later. Is that worth a faster scan, or a
  scan when a launch for an unknown folder is refused? (The refusal happens
  on eumaeus, so the machine never hears of it.)

**MCP results are text.** Every eumaeus tool returns readable text
(`mcp.Done`): the answer on the first line, and the session URL on its own
last line. The fields in [06](06-mcp-tools.md) describe what that text says.
