# agent-boot

**Bring a coding agent online on one of your machines, from your phone.**

agent-boot is a small daemon that runs on a development machine (Ubuntu
first). It does two things and nothing else:

1. **It tells [eumaeus](https://github.com/jroedel/eumaeus) what is here**:
   the project folders worth starting an agent in, and the Claude Code
   sessions that are running or can be resumed, with how old they are.
2. **It does what the phone asks**: start Claude Code in a folder, resume a
   session, or stop one it started. It starts each one with
   [Remote Control](https://docs.claude.com/en/docs/claude-code), so the new
   session shows up in the Claude app on the phone. From then on you work in
   the Claude app, and agent-boot is out of the loop.

```
 phone (Claude app)
   │  "start Claude in sum-app on the desk machine"
   ▼
 eumaeus /mcp  ──── agents_* tools ────┐
   ▲                                   │ queued request
   │ inventory (folders, sessions)     ▼
   └────────────── agent-boot (polls eumaeus, outbound only)
                        │
                        ▼
              tmux ▸ claude --remote-control "sum-app"
                        │
                        └──► the session shows up in the Claude app,
                             and you work with it there
```

agent-boot only ever makes outbound HTTPS calls to eumaeus. It opens no
port to the internet and runs nothing except the drivers it has been
configured with. **What eumaeus serves is decided in eumaeus.** This repository
proposes and adapts; see [docs/05](docs/05-eumaeus-api.md).

## Status

**Docs first.** Nothing is built yet. The documents in [`docs/`](docs/README.md)
decide what the program does and, just as importantly, what it does not. The
scaffolding starts once they are agreed.

## Where to read next

- [docs/01 Overview](docs/01-overview.md): the goal, the user stories, the
  non-goals and the order of work.
- [docs/06 MCP tools](docs/06-mcp-tools.md): what the phone can ask for.
- [docs/README.md](docs/README.md): every document, in reading order.
