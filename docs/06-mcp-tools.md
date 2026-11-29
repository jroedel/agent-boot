# 06: MCP tools

These are the tools we propose eumaeus serve on `/mcp`, so the Claude app on
a phone can see the machines and start, resume or stop sessions. **Eumaeus
decides** whether and how they exist ([05](05-eumaeus-api.md)). This is the
proposal, with the reason for each tool.

They follow eumaeus's conventions:
- names are `<app>_<verb>`, here with the prefix `agents_`;
- every tool declares whether it writes, and eumaeus checks that per tool;
- arguments and results are flat JSON;
- times are RFC 3339 with an offset;
- errors are one sentence saying what to do.

**Seven tools: four read and three write.** Each is there because a story in
[01](01-overview.md) needs it. The table at the end maps stories to tools.

## Read tools

### `agents_list_machines`

> Which of my machines run agent-boot, and are they up?

- **Arguments:** none.
- **Returns, for each machine:**
  - `machine` (name);
  - `online` (seen within about the last two minutes) and `last_seen_at`;
  - `agent_boot_version`;
  - `drivers`, each with its name, version, logged-in state, allowed
    permission modes and the companions it can use;
  - `companions`, each with whether it is available now and, if not, why
    (for example "not logged into the desktop");
  - `roots`;
  - `running_sessions`.

It answers "is the laptop even on?" and gives the machine names that the
other tools take.

### `agents_list_folders`

> What could I start an agent in?

- **Arguments:**
  - `machine` (optional; all machines if omitted);
  - `query` (optional; a case-insensitive substring of the name or path);
  - `limit` (default 25).
- **Returns:** folders sorted by `last_activity_at`, newest first. Each has
  `machine`, `path`, `name`, `branch`, `last_activity_at`, `running`,
  `resumable`, `trust` (per driver) and `flags`, the safety checks
  ([03](03-inventory.md)).

Folders are sorted by activity because "the thing I was working on" is
almost always near the top. `query` is there because the phone user will say
"sum-app", not a full path.

### `agents_list_sessions`

> What's running, and what could I pick up again?

- **Arguments:**
  - `machine` (optional);
  - `folder` (optional; a name or path);
  - `state`: `running`, `resumable` or `all` (default `all`);
  - `max_age` (optional, for example `7d`);
  - `limit` (default 25).
- **Returns, for each session:**
  - `machine`, `driver`, `session_id`, `folder`, `title`, `branch`;
  - `state` and `status` (idle, busy or waiting);
  - `remote_control`, `started_by_agent_boot`;
  - `started_at`, `last_activity_at`, and `age`, a human phrase computed by
    eumaeus from the timestamps (for example "3 hours").

One tool covers both running and resumable sessions, because the phone user
thinks of "my sessions", not of two lists. `started_by_agent_boot` tells the
phone which sessions it can stop.

### `agents_get_request`

> Did it start?

- **Arguments:** `request_id`.
- **Returns:**
  - the request ([05](05-eumaeus-api.md)) and its `state` (queued, claimed,
    succeeded, failed or expired);
  - on success, the session, including its `url`
    (`https://claude.ai/code/session_…`), which opens it in the Claude app,
    and its `name`;
  - on failure, the one-sentence `error`. Failures the phone can act on
    also carry a `code`. For `folder_not_trusted`, that comes with the
    folder's `flags`, so the phone can ask "do you trust it?".

Write tools return as soon as the request is queued, and this tool follows
it. That way no tool call has to wait seconds on a machine, and the MCP
transport stays stateless.

## Write tools

All three return `{request_id, state: "queued", expires_at}` at once.

### `agents_launch_session`

> Start Claude in this folder.

- **Arguments:**
  - `machine`;
  - `folder` (a path or name from `agents_list_folders`);
  - `driver` (default `claude-code`);
  - `name` (optional; the Remote Control session name, defaulting to the
    folder's name);
  - `permission_mode` (optional);
  - `companions` (optional, for example `["browser"]` for a Chrome window
    the agent can drive; [04](04-drivers.md));
  - `trust_folder` (optional, default false). The tool's description tells
    the phone's Claude to **set it only after the user has explicitly said
    they trust this folder**, having been shown its flags, and never on its
    own initiative.
- **Eumaeus checks before queueing:** the folder is in the machine's latest
  inventory, the driver is listed, the permission mode is one the machine
  allows, and each companion is one the driver can use and is available. A refusal at this point is cheaper and clearer than one
  from the machine. The machine checks everything again regardless
  ([07](07-security.md)).

### `agents_resume_session`

> Pick up that session again.

- **Arguments:** `machine`, `session_id`, `name` (optional),
  `permission_mode` (optional), `companions` (optional), `trust_folder`
  (optional, on the same terms as for a launch).
- **Eumaeus checks:** the session is listed as resumable, not running.
- Trust is checked again on every resume, because it can change after a
  session starts ([04](04-drivers.md), "Folder trust").

### `agents_stop_session`

> Stop the one I started.

- **Arguments:** `machine`, `session_id`.
- **Eumaeus checks:** the session is running and `started_by_agent_boot`.
  Sessions started at the desk can't be stopped from the phone.

## Stories to tools

| Story ([01](01-overview.md)) | Tools |
|---|---|
| 1. What can I work on? | `agents_list_folders` |
| 2. Start Claude in sum-app | `agents_launch_session` → `agents_get_request` |
| 3. What's running? | `agents_list_sessions state=running` |
| 4. Pick up yesterday's session | `agents_list_sessions state=resumable` → `agents_resume_session` → `agents_get_request` |
| 5. Stop the one I started | `agents_list_sessions` → `agents_stop_session` → `agents_get_request` |
| 6. Is the laptop on? | `agents_list_machines` |
| 7. Start Claude with a browser | `agents_launch_session companions=["browser"]` → `agents_get_request` |
| 8. At the desk | none: it happens on the machine (`agent-boot attach`) |
| 9. A folder Claude hasn't worked in | `agents_launch_session` → `agents_get_request` (fails: `folder_not_trusted` and flags) → I say I trust it → `agents_launch_session trust_folder=true` → `agents_get_request` |

## Considered and left out

| Tool | Why not, for now |
|---|---|
| `agents_refresh_inventory` | The inventory is sent on every change and at least every 15 minutes, and again after every request. A forced rescan would save minutes at most. It can be added as a fourth request kind if that proves wrong. |
| `agents_rename_session` | Not part of bringing an agent online. A name can be given at launch. |
| `agents_send_prompt`, `agents_read_transcript` | That is relaying the conversation, which Remote Control does. It is a non-goal ([01](01-overview.md)). |
| `agents_list_drivers` | Folded into `agents_list_machines`. |
| `agents_cancel_request` | Requests expire within minutes. Cancelling a launch already in flight would race the machine. Stop the session instead. |

## Open questions

- Should `agents_launch_session` wait a few seconds for the result before
  returning, so the common case needs one call? This trades eumaeus holding
  an MCP call open against the phone making a second call.
- Should `machine` be optional when only one machine is enrolled?
- Does eumaeus want these tools in their own app (`agentsapp`) or in an
  existing one?
