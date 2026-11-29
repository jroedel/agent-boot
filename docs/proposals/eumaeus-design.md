# A proposed design for eumaeus's side of agent-boot

> **Accepted, with changes (eumaeus#335, 2026-11-29).** Eumaeus will build
> this as *Workbench*: `/api/workbench/v1`, `workbench_*` tools, vault
> `workbench` sealed under `server.key`. What it decided is recorded in
> [docs/05](../05-eumaeus-api.md) and [docs/06](../06-mcp-tools.md). This
> file is kept as it was proposed, with its old names.

> **A proposal, not a spec.** Eumaeus owns its API and its code. This is
> how we imagine the server half could be built, written in eumaeus's own
> vocabulary and built from patterns it already has, so that it is cheap to
> accept, change, or turn down. It was written against eumaeus at commit
> `7d7a444` (2026-11-28). The paths it cites are eumaeus's.

The product side, meaning what the phone and the machines need, is in
[docs/05](../05-eumaeus-api.md) and [docs/06](../06-mcp-tools.md). This
document is only about how eumaeus might hold and serve it.

## 1. Where the data lives: a third server-keyed vault, argued

Two principals with different keys need to share this data:

- **The phone** reaches `/mcp` with an OAuth token that carries the `home`
  key and nothing else (`docs/oauth-and-the-home-vault.md`).
- **A daemon** on a machine holds a machine token that carries no key at
  all, exactly like sion-backup's (`backupbus/enroll.go`).

The phone queues requests that the machine must read. The machine writes
inventories that the phone must read. And `home` is only ever opened with
the key carried by the request in hand (`cmd/eumaeus/home.go`), so neither
direction can go through it.

Today, data crosses between principals only through a vault the server
opens with a key file of its own: `comms` and `backup`, listed in
`serverVaults()` (`cmd/eumaeus/vault.go`). The comment above that function
says what we are asking for: *"There are two, and there will not be many
more… Adding a third should be an argument rather than a convenience."*
So here is the argument.

**The proposal:** a vault named `dispatch` (or whatever you prefer), opened
with `vault.FileKey(dispatch.key)` and added to `serverVaults()`, so that
verify, status and the backup archive know about it. We avoided "agent",
which `backupapp/agent.go` already uses for sion-backup's release page.

**Why the server tier, by your own test.** `docs/secrets.md`, "Deciding
where a new secret goes", asks first: *does the server need it with nobody
signed in?* Yes. A machine reports and claims requests at any hour, and no
owner key is present when it does. *Does it need to survive an unattended
restart?* Yes, for the same reason `backup.key` does. A machine waiting to
be told to start a session can't wait for somebody to type a password after
a deploy.

**Why a vault of its own, by your own rule.** `docs/before-stage-5.md` §4
says vaults are drawn "by who may see it together": *"Add a fourth vault
when something new has a different audience, not when something new has a
different package."* The audience here is the owner, through any agent or
OAuth token, together with the owner's own daemons. That isn't the fleet's
audience, where the admin manages other people's laptops. It isn't `comms`'
audience either.

**What a copy of the disk yields.** The threat model in `docs/envelope.md`
is a copy of the server's disk. With `dispatch.key` beside it, such a copy
reads:

- project folder paths and their git branches;
- coding-agent session titles, which each machine can turn off
  (`send_titles = false`, [docs/03](../03-inventory.md));
- requests, which expire within minutes and are purged within days;
- machine names and versions;
- machine tokens, as hashes only.

There are no secrets, no file contents, no transcripts and no prompts:
agent-boot never sends them ([docs/07](../07-security.md)). The copy can't
be used to start anything either. Queueing a request takes an authenticated
call to the running server, and every machine checks every request again
against its own configuration.

**One thing it costs nobody: OAuth stays as it is.** The tools live on
`/mcp` and open `dispatch` with the server's key. The phone's OAuth token
reaches them the way a `-vaults none` agent token already reaches `comms`.
Nothing about `oauth-and-the-home-vault.md` has to be reopened.

**Alternatives we considered and would not ask for:**

| Alternative | Why not |
|---|---|
| Tables inside `backup` | It's a different audience, and agent-boot reads often. Its polls would queue behind the fleet's vault lock, and the fleet's behind them. |
| Machine tokens minted with `-vaults home` | Every machine would carry a 90-day bearer token holding the key to the owner's whole tracker: the opposite of "a key to one room". |
| The phone writes to `home`, and a server task copies it across | That is server initiative with a held key, which `docs/tasks.md` rules out. |

## 2. Code layout, mirroring the backup fleet

The fleet API is the closest thing eumaeus has, and almost every piece has
a counterpart:

| Piece | Modelled on |
|---|---|
| `cmd/eumaeus/dispatch.go`: `dispatchUnitOver`, Migrate once per process | `cmd/eumaeus/fleet.go` (`backupUnitOver`) |
| `business/domain/dispatch/dispatchbus`: enrollment, tokens, inventory, requests; `Invalid{Field,Sentence}` | `business/domain/backup/backupbus` |
| `business/domain/dispatch/stores/dispatchdb`: `schema.sql`, `schemaVersion`, `Migrate`, RFC 3339 text via `ts()` | `backupdb` |
| `app/domain/dispatchapp`: REST under `Public`, its own `authenticated()`, `buffered.go`, `apiError{error,field}`, a per-IP limiter on the claim | `app/domain/backupapp` |
| `dispatchapp.Tools()`, concatenated in `agentHandler` | `tasksapp`, `commsapp` |
| An owner page at `/dispatch` (machines, last seen, issue code, revoke), plus a CLI equivalent | `/fleet` pages and their CLI |

**Tables** (names are illustrative):

```
dispatch_codes      hash, machine_id, expires_at, consumed_at, attempts, locked_at, created_at, issued_by
dispatch_machines   id, name, created_at, last_seen_at, agent_boot_version, retired_at
dispatch_tokens     machine_id PK, token_hash UNIQUE, created_at, revoked_at
dispatch_inventory  machine_id PK, body (JSON), etag, received_at
dispatch_requests   id, machine_id, kind, driver, folder, session_id, name, permission_mode,
                    companions (JSON), trust_folder, created_by, created_at, expires_at,
                    claimed_at, finished_at, status, result (JSON)
```

Tokens copy `drawToken`, and `hashToken` gets its own domain prefix
(`"eumaeus dispatch token v1\x00"`), so a fleet token can never authenticate
here or the other way round.

## 3. The machine-facing routes

`/api/dispatch/v1`, mounted under `Public`, like the fleet's, since its
callers "will never hold a browser session".

| Route | What it does |
|---|---|
| `POST /enrollments/claim` | The fleet's claim, unchanged in spirit: an 8-character Crockford code, a 15-minute life, 5 attempts, the per-IP limiter, and 409 once consumed. Returns the machine token. |
| `GET /machines/me` | Machine name, `api.serves`, `pending_requests`. ETag/304. **No cadence field**: Decision 27 is right, and we don't ask for it back. |
| `PUT /machines/me/inventory` | Replaces the machine's snapshot ([docs/03](../03-inventory.md)): validated, stored with its ETag, and size-capped. We suggest about 256 KiB, above the fleet's 64 KiB `maxBody`. A large machine reports tens of KiB. |
| `GET /machines/me/requests` | Requests queued for this machine that haven't expired. ETag/304. |
| `POST /machines/me/requests/{id}/claim` | One conditional `UPDATE … SET claimed_at = ? WHERE id = ? AND machine_id = ? AND claimed_at IS NULL AND expires_at > ?`, checked by `RowsAffected`, as in `backupdb/enroll.go`'s code claim. 409 if lost or expired. |
| `POST /machines/me/requests/{id}/result` | `succeeded` with the session (including its claude.ai `url`), or `failed` with one sentence. It may carry a `code` and `flags`; the first code is `folder_not_trusted` ([docs/04](../04-drivers.md), "Folder trust"). |

A revoked or retired token gets 401, which agent-boot treats as terminal,
exactly as sion-backup does.

**The contract** would be its own `docs/openapi-dispatch.yaml`, with a copy
of `openapi_test.go`'s route-diff test and a place in `make api-check`.
agent-boot would vendor that file and drop its own description of the
contract, which is what sion-backup asked for in #121.

## 4. Cheap polls, and nothing on a timer

**The cadence is agent-boot's.** Decision 27 says the cadence is the
client's, exclusively, and that what the server owes is an answer that is
"correct, cheap and atomic whenever it is asked for". agent-boot intends to
ask `GET …/requests` about every 5 seconds, because someone holding a phone
is waiting for "started". We want to show that this costs eumaeus little:

- **Each poll is one short, read-only unit.** It opens the vault (about
  5 ms at this size, by the table in `foundation/vault/vault.go`) and
  answers 304 when nothing has changed.
- **No write on every poll.** The fleet's `NoteTokenUse` writes on every
  call, which re-seals and writes the vault each time. Here, `last_seen_at`
  would be written only when the stored value is more than about a minute
  old. Most polls are then read-only units with no write-back, and "online"
  on the phone stays accurate to the minute.
- **No scheduler.** `docs/tasks.md` says "Nothing here runs on a timer",
  and this design adds none:
  - Expiry is worked out when a request is read: past `expires_at`, it reads
    as `expired`.
  - A claimed request with no result after a few minutes reads as `failed`
    ("the machine stopped answering").
  - Finished and expired rows are purged opportunistically during writes,
    the way the limiter prunes during calls.

**Long-poll: not requested.** If 5-second polling ever proves too slow, a
safe shape exists, and we've written it down only so it isn't rediscovered
badly. Check the token in one short unit and release the lock. Then wait
outside any unit, on an in-process per-machine signal raised by the MCP
tool that queued the request (it runs in the same process), capped below
the 30-second `WriteTimeout` and ended early at shutdown. Finally, read
what is queued in a second short unit. The obvious version, waiting inside
the authenticated wrapper, would hold the vault lock for the whole wait and
break the rule in `foundation/vault/vault.go`: "No network I/O inside a unit
of work". `scripts/check-vault-locks` exists to refuse it.

## 5. The MCP tools

The seven `agents_*` tools of [docs/06](../06-mcp-tools.md), declared like
every other eumaeus tool:

- `mcp.Tool{Name, Title, Description, Schema, Writes, Call}`, with strict
  `mcp.Arguments`.
- `agents_launch_session`, `agents_resume_session` and `agents_stop_session`
  are `Writes: true`, so a read-only token is refused through the existing
  `CanWrite` path.
- Results are `mcp.Done` text, as every eumaeus tool's are. Lists are
  rendered as lines a person can read aloud ("desk: sum-app, main, active
  3 hours ago, 1 running").
- **Queue-time checks** against the machine's latest inventory: the folder
  is known, the driver is listed, the permission mode is allowed, the
  companion is available. A refusal is `mcp.Failed` with one sentence. The
  machine checks everything again, so these checks are for clarity, not
  safety.
- **`trust_folder` and `permission_mode`** say in their descriptions that
  they are set only after the user has explicitly asked for them, never on
  the model's own initiative.
- **`created_by`** records the credential label (as `tasksapp`'s
  `agentActor` does), so the `/dispatch` page can show who queued what.
- **A golden tools-list test**, like `commsapp/toolslist_test.go`.

## 6. Questions for you

- Is a third server-keyed vault acceptable, given the argument in §1? If
  not, where would you put data that two keyless principals share?
- The name: `dispatch`, or something else.
- How long to keep finished requests. We'd suggest 7 days, enough to answer
  "what did I start on Tuesday?".
- Is the `/dispatch` page wanted from the start, or is the CLI enough at
  first?
- The inventory size cap.

Whatever you decide, agent-boot follows it. Until then, it builds against a
fake that follows this document.
