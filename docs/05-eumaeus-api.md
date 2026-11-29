# 05: The eumaeus API

**Eumaeus is the source of truth for this API.** This document is
agent-boot's view of it. Before eumaeus has decided anything, that view is a
**proposal**, filed as an issue on `jroedel/eumaeus`
([draft](proposals/eumaeus-issue.md)). Once eumaeus has decided, this
document records what it decided, and the client follows. When this
document and eumaeus disagree, eumaeus is right and this document is
corrected.

When eumaeus publishes its OpenAPI contract for these routes, a copy is
vendored here, with the commit it came from, and the client's tests run
against it. sion-backup does the same for the backup fleet API.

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
- **`GET /machines/me` is the heartbeat.** It carries `poll_after_seconds`,
  supports ETag/304, and lists in `api.serves` which routes this deployment
  answers, so the client never infers a feature from an error status.
- **A revoked token gets 401**, which is terminal: the client stops and says
  so.
- **Errors** are `{"error": "<one sentence>", "field": "<optional>"}`.
- **Timestamps** are RFC 3339 with an offset.

## The routes we propose

All routes are under `/api/agents/v1`. Eumaeus decides the real prefix,
names and shapes.

| Route | Auth | What it does |
|---|---|---|
| `POST /enrollments/claim` | none (single-use code, rate limited) | Trades an enrollment code for `{machine_id, token}`. Repeat claims get 409. |
| `GET /machines/me` | machine token | Heartbeat. Returns machine name, `poll_after_seconds`, `api.serves`, and `pending_requests` (a count). Supports ETag/304. |
| `PUT /machines/me/inventory` | machine token | Replaces this machine's inventory ([03](03-inventory.md)) with the body. Idempotent. |
| `GET /machines/me/requests?wait=N` | machine token | Requests queued for this machine and not yet claimed. With `wait`, the call is held for up to N seconds until one arrives (optional; see below). |
| `POST /machines/me/requests/{id}/claim` | machine token | Claims a request. Single-use: a second claim, or a claim after the request expired, gets 409. |
| `POST /machines/me/requests/{id}/result` | machine token | Reports `succeeded` or `failed`, with the result or the one-sentence error. |

### A request

```json
{
  "id": "req_…",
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
   └── expires_at ──▶ expired      (eumaeus marks it; a machine never claims an expired request)
                      └── no result within a few minutes of claim ▶ failed ("the machine stopped answering")
```

**A request expires.** A launch asked for at 9:00 from a phone must not fire
at 14:00 because the laptop happened to wake up. We propose a short default
of about five minutes. A machine that comes back after that finds nothing to
do, and the phone was already told "the machine didn't pick it up".

**The phone polls the request, not the machine.** `agents_get_request`
([06](06-mcp-tools.md)) reads the request's state from eumaeus, so the phone
never waits on a connection to the machine.

## How fast a phone request is picked up

This is the one place where the fleet pattern fits less well. A backup
daemon can poll every few minutes. Someone holding a phone and waiting for
"started" can't wait that long. We see three options and offer them in
order of preference. Choosing between them is eumaeus's call:

1. **Long-poll on `GET …/requests?wait=N`.** The call is an ordinary request
   that eumaeus answers late, as soon as something is queued or after N
   seconds. There is no new transport, no session and no push. Pickup takes
   about a second, and an idle machine makes one call per N seconds.
2. **A short `poll_after_seconds` while something is pending.** Eumaeus
   already decides the interval. It could hand out, say, 5 seconds to every
   machine while any request is queued for it, or for a minute after an
   `agents_*` tool was used, and 60 seconds otherwise. There is no new
   mechanism at all. Pickup takes about 5 seconds once the next heartbeat
   lands.
3. **A fixed short interval.** This is the simplest option and the most
   wasteful.

Whichever is chosen, the client follows `api.serves`. If it lists the `wait`
parameter, the client long-polls. If not, it obeys `poll_after_seconds` as
it is given.

## Errors and backoff

| Response | Client does |
|---|---|
| 401 | Stops polling. Logs and reports "this machine's token was revoked; enroll again". The unit stays up so `status` can say why. |
| 403, 404 on a route `api.serves` lists | Logs as a contract mismatch; retries at the heartbeat interval |
| 409 on claim | Another claim won or the request expired; drops it silently |
| 429, 5xx, network | Exponential backoff with jitter, capped at 5 minutes. Resumes the normal pace on the first success. |

## Open questions

These are for eumaeus to answer:

- **Which vault holds machines, inventories and requests?** The Claude app
  connects through OAuth, which carries the `home` vault and nothing else
  (eumaeus `docs/oauth-and-the-home-vault.md`). The phone-facing tools
  therefore need their data reachable from `home`, or a deliberate argument
  for something else.
- Should enrollment reuse the `/fleet` admin page and code format, or get
  its own?
- Long-poll, adaptive `poll_after_seconds`, or something else?
- What request expiry is right?
