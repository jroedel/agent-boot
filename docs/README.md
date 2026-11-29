# agent-boot documentation

These documents decide what the program does before it is built. v0.1.0
is built from them; where the code and a document turn out to differ, one
of them is corrected in the same pull request. They are
ordered by dependency: first what the program is for and its shape, then
what it knows, then what it does, then what it asks eumaeus for, and last
how it reaches a machine and stays healthy there.

| Doc | What it decides | Status |
|---|---|---|
| **Foundation** | | |
| [01 Overview](01-overview.md) | The one goal, the user stories, what is out of scope, the order of work | built (v0.1.0) |
| [02 Architecture](02-architecture.md) | One binary, the poll loop, the process model, the code's layout, where files live | built (v0.1.0) |
| **What it knows and does** | | |
| [03 Inventory](03-inventory.md) | Which folders and sessions are reported, where each fact comes from, what never leaves the machine | built (v0.1.0) |
| [04 Drivers](04-drivers.md) | The driver interface, the shared terminal layer, the Claude Code driver, and companions such as a browser | built (v0.1.0) |
| **Eumaeus** | | |
| [05 The eumaeus API](05-eumaeus-api.md) | The machine-facing contract eumaeus accepted (Workbench): enrollment, heartbeat, inventory, requests; the contract itself is vendored beside it | built (v0.1.0), off until enrolled |
| [06 MCP tools](06-mcp-tools.md) | The `workbench_*` tools on eumaeus, and how eumaeus decided they behave | agreed with eumaeus |
| [07 Security](07-security.md) | Who can make this machine do what, and how it is limited locally | built (v0.1.0) |
| **Delivery** | | |
| [08 Install, update and releases](08-install-update-and-releases.md) | The systemd user unit, enrollment, push to deploy, self-update and rollback | built (v0.1.0) |
| [09 CI and operations](09-ci-and-operations.md) | CI workflows, Make targets, logs, health checks, diagnosing a machine from afar | built (v0.1.0) |
| **Later** | | |
| [10 Later](10-later.md) | Ideas that were considered and kept out, so scope doesn't creep | outline |
| **Proposals** | | |
| [Eumaeus design](proposals/eumaeus-design.md) | How we imagined eumaeus could build its side; accepted with changes | accepted |
| [Eumaeus issue](proposals/eumaeus-issue.md) | The text of the issue filed on `jroedel/eumaeus` | filed |

Status is one of **outline** (headings and what is known), **drafting**
(being worked through), or **agreed** (signed off).

A document with questions still open ends with its **Open questions**. When
the documents don't answer a question, it goes there instead of being
decided in code.
