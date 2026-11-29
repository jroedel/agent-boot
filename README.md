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
 eumaeus /mcp  ──── workbench_* tools ────┐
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

**Being built.** The self-updating daemon and the inventory are released.
Claude Code sessions can be started, resumed, stopped and watched from a
terminal on the machine (`agent-boot launch`, `resume`, `stop`, `attach`),
each one pops up in a terminal window when you're logged into the desktop,
`--browser` gives the agent a Chrome window to drive, and `--prompt` gives it
its first message. The eumaeus client is built and off by default
(`agent-boot enroll`, then `[eumaeus] enabled`); v0.1.0 follows, in the order
of [docs/01](docs/01-overview.md). The documents in [`docs/`](docs/README.md)
decide what the program does and, just as importantly, what it does not.

## Installing

On the machine, as the person who uses Claude Code there (no sudo):

```sh
curl -fLO https://github.com/jroedel/agent-boot/releases/latest/download/agent-boot-linux-amd64
chmod +x agent-boot-linux-amd64
./agent-boot-linux-amd64
```

It installs itself in `~/.local/bin`, asks where your projects are, and
starts as a systemd user service. From then on it updates itself within the
hour of every release. `agent-boot uninstall` removes it.

## Where to read next

- [docs/01 Overview](docs/01-overview.md): the goal, the user stories, the
  non-goals and the order of work.
- [docs/06 MCP tools](docs/06-mcp-tools.md): what the phone can ask for.
- [docs/README.md](docs/README.md): every document, in reading order.
