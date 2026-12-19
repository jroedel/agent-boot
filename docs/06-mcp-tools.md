# 06: MCP tools

These are the tools eumaeus serves on `/mcp`, so the Claude app on a phone
can see the machines and start, resume or stop sessions. **Eumaeus
decides** how they behave ([05](05-eumaeus-api.md)). We proposed them in
eumaeus#335, and eumaeus accepted all seven on 2026-11-29 under the
*Workbench* name, in their own app (`workbenchapp`). This document keeps the
reason for each tool, and records how eumaeus decided it behaves.

They follow eumaeus's conventions:
- names are `<function>_<verb>`, here `workbench_`;
- every tool declares whether it writes, and eumaeus checks that per tool;
- **results are `mcp.Done` text**, not JSON: the answer on the first line,
  and the session URL on its own last line. The fields below say what the
  text carries;
- errors are one sentence saying what to do.

**Decided by eumaeus, across all the tools:**
- **Owner only.** Staff who hold OAuth access for messaging get a refusal.
- **`machine` is optional** when exactly one online computer has a folder
  by that name. Folders match by exact name, then by a unique substring.
  If more than one matches, the tool lists the candidates and queues
  nothing.
- **Nothing is queued for a computer not seen in the last 2 minutes.** The
  tool says when it was last seen, and names another online computer with
  the same folder if there is one.

**Seven tools: four read and three write.** Each is there because a story in
[01](01-overview.md) needs it. The table at the end maps stories to tools.

## Read tools

### `workbench_list_machines`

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

### `workbench_list_folders`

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

### `workbench_list_sessions`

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

### `workbench_get_request`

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
    folder's `flags`, which eumaeus words as consequences ("Claude will be
    able to read .env"), so the phone can ask "do you trust it?".

**It waits up to 20 seconds** for the request to finish before answering
(eumaeus's decision). In the usual case the phone makes two calls, the write
and this, and gets one answer. Write tools return at once, because a write
that timed out would leave the model unsure whether it queued, and it might
ask again. A read is safe to repeat.

## Write tools

All three return `{request_id, state: "queued", expires_at}` at once.

### `workbench_launch_session`

> Start Claude in this folder.

- **Arguments:**
  - `machine` (optional when the folder name is unique among online
    computers);
  - `folder` (a path or name from `workbench_list_folders`);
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

### `workbench_resume_session`

> Pick up that session again.

- **Arguments:** `machine`, `session_id`, `name` (optional),
  `permission_mode` (optional), `companions` (optional), `trust_folder`
  (optional, on the same terms as for a launch).
- **Eumaeus checks:** the session is listed as resumable, not running.
- Trust is checked again on every resume, because it can change after a
  session starts ([04](04-drivers.md), "Folder trust").

### `workbench_stop_session`

> Stop the one I started.

- **Arguments:** `machine`, `session_id`.
- **Eumaeus checks:** the session is running and `started_by_agent_boot`.
  Sessions started at the desk can't be stopped from the phone.

## Stories to tools

| Story ([01](01-overview.md)) | Tools |
|---|---|
| 1. What can I work on? | `workbench_list_folders` |
| 2. Start Claude in sum-app | `workbench_launch_session` → `workbench_get_request` |
| 3. What's running? | `workbench_list_sessions state=running` |
| 4. Pick up yesterday's session | `workbench_list_sessions state=resumable` → `workbench_resume_session` → `workbench_get_request` |
| 5. Stop the one I started | `workbench_list_sessions` → `workbench_stop_session` → `workbench_get_request` |
| 6. Is the laptop on? | `workbench_list_machines` |
| 7. Start Claude with a browser | `workbench_launch_session companions=["browser"]` → `workbench_get_request` |
| 8. At the desk | none: it happens on the machine (`agent-boot attach`) |
| 9. A folder Claude hasn't worked in | `workbench_launch_session` → `workbench_get_request` (fails: `folder_not_trusted` and flags) → I say I trust it → `workbench_launch_session trust_folder=true` → `workbench_get_request` |

## Considered and left out

| Tool | Why not, for now |
|---|---|
| `workbench_refresh_inventory` | The inventory is sent on every change and at least every 15 minutes, and again after every request. A session started or closed at the desk is sent within seconds. A forced rescan would save minutes at most. It can be added as a fourth request kind if that proves wrong. |
| `workbench_rename_session` | Not part of bringing an agent online. A name can be given at launch. |
| `workbench_send_prompt`, `workbench_read_transcript` | That is relaying the conversation, which Remote Control does. It is a non-goal ([01](01-overview.md)). |
| `workbench_list_drivers` | Folded into `workbench_list_machines`. |
| `workbench_cancel_request` | Requests expire within minutes. Cancelling a launch already in flight would race the machine. Stop the session instead. |

## Open questions

All three questions this document asked were answered by eumaeus:
- the launch tool doesn't wait, `workbench_get_request` does (20 s);
- `machine` is optional when the folder is unambiguous;
- the tools live in their own app, `workbenchapp`.
