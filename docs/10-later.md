# 10: Later

These ideas were considered and kept out of the first version. They are
written down so they are not lost, and so that they get **decided rather
than drifted into**. Moving one into scope means updating
[01](01-overview.md) first, in its own pull request.

## Plausible next steps

- **More drivers.** Another coding agent CLI that can be driven remotely
  could be added as a second driver ([04](04-drivers.md)), and nothing else
  would change. Not built until one is actually wanted and has its own
  remote-control story, because a driver that can only start an agent the
  phone can't reach doesn't serve the goal.
- **macOS.** launchd instead of systemd, and something instead of
  `systemd-run --scope` to keep sessions out of the daemon's process tree.
  The Go code is portable. The process model and the installer are not.
- **A page on eumaeus.** The same list of machines, folders and sessions as
  the MCP tools, with launch and resume buttons, for when talking to Claude
  is the slow way. It is eumaeus's to build.
- **Worktree launches.** Start a session in a fresh git worktree of the
  folder (`claude remote-control --spawn worktree`), so two sessions on one
  repository don't share a working tree.
- **Notifications.** Tell the phone when a session is `waiting` for input.
  The Claude app may already do this for Remote Control sessions, so check
  that before building anything.
- **A browser with nobody logged in.** Chrome on a virtual display (for
  example Xvfb) would let the browser companion work on a machine nobody is
  logged into. Whether the Claude extension and its sign-in work there is
  unknown. Until it is tried, the browser requires a desktop login
  ([04](04-drivers.md)).

- **More safety checks** on folders ([03](03-inventory.md)). For example:
  a folder writable by other users, a git remote on an unfamiliar host,
  symlinks leading out of the root, or large untracked binaries. Each one
  is added only if it is cheap and its flag means something.
- **Restart a session from the phone.** One request that stops a session
  and resumes it, for when it has to start again to pick up new settings,
  such as its MCP servers. Stop and then resume does the same today, and a
  session closed at the desk can be resumed within seconds
  ([03](03-inventory.md)). It would need a fourth request kind, which is
  eumaeus's to add, and [07](07-security.md) would have to allow it. The
  rule for stop would still hold: only a session agent-boot started.
- **Warning before the agent's login expires.** Claude Code shows "Your
  login expires in 3 days". Reporting that would need a driver-specific
  fact with no obvious equivalent for other agents, so it waits.

## Probably never

- **Relaying the conversation through eumaeus.** Remote Control does it
  better, and eumaeus deliberately has no streaming.
- **Showing transcripts or files on the phone.** Resume the session instead.
- **Cloning repositories or creating projects from the phone.** Start an
  agent in a parent folder and ask it.
- **Running arbitrary commands.** This is a launcher, not a remote shell
  ([07](07-security.md)).
- **Several users on one machine.** One agent-boot per user would work, but
  nothing is designed for it.
- **Push from eumaeus.** Polling every few seconds is enough, and cheap there
  ([05](05-eumaeus-api.md)).
