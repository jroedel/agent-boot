# 07: Security

agent-boot lets a request that arrives over the internet start a coding
agent on a machine. That agent can edit files and run commands. So this
document answers one question: **who can make this machine do what, and
what stops them from doing more?**

## The trust chain

```
the phone ──OAuth──▶ eumaeus ──queued request──▶ agent-boot ──▶ driver ──▶ claude --remote-control
                                                                              │
                                     my Claude account ◀── Remote Control ────┘
```

For a session to do anything, **two separate accounts** have to be in hand:
1. **Eumaeus**: only an account that can reach the `workbench_*` tools can
   queue a request at all.
2. **Claude**: the session started is attached to the Claude account logged
   in on the machine. Only that account can drive it, through the Claude
   app or claude.ai. Someone who can queue requests but isn't me can start
   a session, and, with an opening prompt, give it its first message, but
   can't type anything after that, or answer it when it asks permission.

The local rules exist so that the first account alone can never do more
than start, resume or stop an agent in a place I have listed.

## What a request can do, decided by the machine

Eumaeus checks requests before queueing them ([06](06-mcp-tools.md)), but
**the machine checks everything again** and treats eumaeus's checks as a
convenience, never a guarantee:

| Check | Refused when |
|---|---|
| Kind | not `launch`, `resume` or `stop` |
| Driver | not enabled in this machine's config |
| Folder (launch) | not under a configured root, not in the current inventory, or not existing. The path is resolved with symlinks followed, then checked again. |
| Session (resume) | not known to the driver as resumable, or currently running. The folder is the session's own recorded cwd, never one taken from the request. That folder's trust is checked again, as for a launch. |
| Session (stop) | not in this agent-boot's started-sessions file |
| Permission mode | not in `allowed_permission_modes`. It is refused, not downgraded. The mode is always passed explicitly, because Remote Control would otherwise turn on auto mode ([04](04-drivers.md)). |
| Companions | not enabled in this machine's config, not usable by the driver, or not available now |
| Folder trust | the folder isn't trusted by the driver and the request lacks `trust_folder`, or it has `trust_folder` and the machine sets `allow_trust_from_phone = false` |
| Opening prompt | from the phone on a machine that sets `allow_opening_prompt = false`; longer than 8 KiB; not UTF-8 text; or holding a control character other than a newline or a tab |
| Name | longer than 64 characters, or contains anything other than letters, digits, space, `-`, `_` and `.` |
| Expiry | `expires_at` has passed |

**A request never carries a command, an argument list, an environment
variable or a path to a program.** The driver builds the command line from
fixed parts and validated values, and runs it without a shell (`exec`, not
`sh -c`). A name goes in as one argument. The only way to run something
other than the agent is to change agent-boot's code, which is a reviewed
pull request ([08](08-install-update-and-releases.md)).

## An opening prompt

A launch or resume may carry a prompt, the session's first (or next)
message ([04](04-drivers.md)), so that "start Claude in sum-app and fix the
flaky test" is one step from the phone. It changes the promise above:
someone who can queue requests can now tell the agent what to do first,
which before took the Claude account. What still limits it:

- **The permission mode decides what the agent may do without asking.** In
  `manual` and `plan`, the defaults, it asks in the Claude app before
  editing a file or running a command, and only the Claude account can
  answer. In `acceptEdits` it edits without asking. Reading files in the
  folder is allowed in every mode.
- **A machine can refuse prompts from the phone** (`allow_opening_prompt`,
  on by default). One typed at the desk is always allowed. The inventory
  reports the setting as the driver's `opening_prompt`, so eumaeus can
  refuse a prompt for a machine that wouldn't take it before queueing it.
- **It is checked like everything else**: at most 8 KiB of text, no control
  characters but newlines and tabs. It goes to the agent as one argument,
  after `--`, never through a shell.
- **It is conversation, so it is treated as conversation**: never logged,
  never in the inventory, never in the started-sessions file.

Eumaeus accepted carrying it ([eumaeus#343](https://github.com/jroedel/eumaeus/issues/343)):
owner-only, at most 8192 bytes, refused for a machine that doesn't report
`opening_prompt`, sent to the machine only in the answer to its claim and
cleared on eumaeus as the claim is recorded. Eumaeus never logs it either.

## Trusting a folder is my decision

An agent's trust prompt exists because a folder can carry configuration that
runs code the moment a session starts, such as hooks or MCP servers. So
agent-boot never trusts a folder by itself, and treats the configured roots
as places to *look*, not places that are trusted. Trust from the phone
takes an explicit `trust_folder: true` on one request, after a failed first
launch has shown me the folder's flags ([04](04-drivers.md), "Folder
trust"). A machine can switch this off and require the desk. The driver
answers the agent's own prompt and never writes the agent's files, so the
result is exactly what a person at the keyboard would have done.

## The browser is the user's own

The browser companion opens the user's normal Chrome profile, with its
sign-ins ([04](04-drivers.md)). An agent given the browser can act on
websites as the user. That is the point of the feature, and it is also the
widest power a request can grant. So it is opt-in twice: the machine has to
enable it (`[companions.browser] enabled`), and each request has to ask for
it. The server can't turn it on for a machine that hasn't.

## What leaves the machine

Only the inventory ([03](03-inventory.md)) and request results:
- folder paths and names, git branches and commit times;
- session IDs, titles (unless `send_titles = false`), states, statuses and
  timestamps, for running sessions and for closed ones inside
  `resumable_max_age` (14 days unless set) only. An older session can't be
  seen or resumed from the phone ([03](03-inventory.md), "Resumable");
- the machine's name, OS, architecture, agent-boot version, and each
  driver's version and logged-in state;
- on failure, the one-sentence error and, for a launch that didn't come up,
  the last few lines of the terminal. That output is the agent's own startup
  text, never conversation.

**Never:** prompts (an opening prompt arrives from eumaeus, and nothing
goes back), replies, transcripts, file contents, environment variables, or
anything from `~/.claude` except the fields listed in
[03](03-inventory.md).

## Secrets on the machine

| Secret | Where | Protection |
|---|---|---|
| Machine token | `~/.local/share/agent-boot/machine-token` | 0600, read only by agent-boot. It is never logged, and only its last 4 characters appear in `status`. |
| Enrollment code | typed once into `agent-boot enroll`, never stored | single-use and short-lived, on eumaeus's side |
| Claude Code's login | Claude Code's own files | agent-boot never reads or copies it |

The token is scoped to one machine. Revoking it on eumaeus gets a 401,
which agent-boot treats as terminal ([05](05-eumaeus-api.md)). Re-enrolling
issues a new token.

## Releases are a trust path too

A merge to `main` becomes code running on every machine within the hour
([08](08-install-update-and-releases.md)). So:
- `main` is protected, and every change is a pull request merged by a person;
- releases are signed with an Ed25519 key whose private half only the
  release workflow can use, set by a person;
- the binary refuses any update whose `SHA256SUMS` signature doesn't verify
  against the public key compiled into it.

Taking over the GitHub repository is not enough to push code to the
machines. The attacker would also need the signing key.

## The repository is public

Nothing private is ever committed: no token, no real config, no machine
names other than examples, no session titles, no transcripts, no personal
email addresses. Test fixtures are invented. Recorded Claude Code files used
in tests are written by hand, never copied from a real `~/.claude`.

## Open questions

- Should a machine be able to require that launches come only for folders it
  has explicitly marked as allowed (`include`), rather than anything found
  under its roots?
- Should a launch with `acceptEdits` or a wider mode need something more on
  eumaeus's side, such as a confirmation step?
