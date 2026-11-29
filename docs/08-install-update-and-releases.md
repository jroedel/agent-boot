# 08: Install, update and releases

The machines agent-boot runs on are the ones I am away from. That is the
whole point. So **it has to keep itself up to date, and every merge to
`main` has to be the update it gets**, with nobody at the keyboard.

Almost everything here is carried over from two sibling projects:

- [reconcile-checks](https://github.com/jroedel/reconcile-checks)
  `docs/10-install-update-and-releases.md`, for the release pipeline, the
  signing and the update steps;
- [sion-backup](https://github.com/jroedel/sion-backup), for running as a
  systemd daemon: restarting through systemd, hourly checks, and probation
  decided at start.

Read the pull request a rule came from before changing it.

## Installing

**The program installs itself**, as reconcile-checks does. On a new machine,
as the person who uses Claude Code there (never with sudo):

1. Download `agent-boot-linux-amd64` (or `-arm64`) from the latest GitHub
   release. Optionally check it against `SHA256SUMS`
   (`sha256sum -c --ignore-missing SHA256SUMS`).
2. `chmod +x` it and run it, with no arguments.

A release run that way, from anywhere other than `~/.local/bin`, installs
itself:

1. It copies itself to `~/.local/bin/agent-boot`, where it can replace itself
   when it updates. A newer copy already there is kept.
2. If there is no config, it writes `~/.config/agent-boot/config.toml` (0600)
   from the example built into it, with `machine_name` set to the hostname.
   At a terminal it asks where the projects are, suggesting the folders that
   exist out of `/opt/projects`, `~/projects`, `~/code`, `~/src` and
   `~/work`. Without a terminal it takes those folders. `--roots` answers in
   advance. An existing config is kept as it is.
3. It checks that `tmux` and `claude` are on the PATH, and says what is
   missing.
4. It writes `~/.config/systemd/user/agent-boot.service`, pointed at the
   installed program, then runs `daemon-reload`, `enable` and `restart`.
   A config without roots gets the unit installed but not started.
5. It turns on lingering (`loginctl enable-linger`). Without it, the user's
   systemd manager stops when the last login ends, and a machine that is
   switched on but not logged into would never pick up a request, which is
   exactly the case this tool is for. If the machine's policy refuses, it
   prints the command for an administrator.

`agent-boot install` does all of this on purpose, and is safe to run again.
A development build (anything but a strict vX.Y.Z) never installs itself on
a bare run; it prints its usage instead.

Then **enrollment**: the admin mints a one-time code on eumaeus
([05](05-eumaeus-api.md)), and on the machine a person runs
`agent-boot enroll <code>`. The token is written 0600 and the unit picks it
up on its next loop. The code is the only thing ever typed. Nothing secret
goes into the config.

**Nothing here needs root**, and nothing may. The account the agents run
under is often not an administrator (on the first machine it isn't): the
binary is in `~/.local/bin`, the units are user units, updates replace the
program in place, and sessions run in user scopes. Two things can need an
administrator, once:
- **Installing packages** such as `tmux`. The installer only checks and
  says what is missing.
- **Lingering.** polkit's default lets a user enable it for themselves
  (`org.freedesktop.login1.set-self-linger`; true on the first machine). If
  a machine's policy refuses, the installer prints the exact command for an
  administrator: `sudo loginctl enable-linger <user>`.

### The unit

```ini
[Unit]
Description=agent-boot — brings coding agents online on request
Documentation=https://github.com/jroedel/agent-boot
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%h/.local/bin/agent-boot daemon
Restart=always
RestartSec=10s
StandardOutput=journal
StandardError=journal
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=default.target
```

The sandboxing applies to agent-boot only. Sessions are started by the user
manager in their own scopes ([02](02-architecture.md), "Process model"), so
they inherit none of it. They run exactly as a session started at the
desk would.

## Push to deploy: a merge to `main` is a release

This is reconcile-checks' pipeline (`.github/workflows/release.yml`),
unchanged in substance:

1. **Trigger**: every push to `main`, except changes only to `docs/**`,
   `**.md` or `.claude/**`. A docs-only merge releases nothing. Releases run
   one at a time, in merge order (`concurrency: release`, never cancelled).
2. **Version**: semver, from the latest published release. The first
   release is v0.0.1; the releases on the way to the first usable one are
   v0.0.N, and the pull request that makes it usable at the desk carries
   `release: minor`, which makes it v0.1.0.
   `scripts/releaseversion` bumps the patch by default, or the minor or
   major version when the merged PR carries the label `release: minor` or
   `release: major`. A commit that was already released is skipped. **Nobody
   tags by hand.** Publishing the release creates the tag.
3. **Build**: `make release-all` builds `dist/agent-boot-linux-amd64` with
   `-trimpath -ldflags '-s -w -X main.version=… -X main.releaseKey=…'`.
   `make checksums` writes `SHA256SUMS`, and `scripts/releasekey sign`
   writes `SHA256SUMS.sig` (raw Ed25519 over the file, base64).
4. **Gates**, in order:
   - lint and unit tests again, on the merged commit;
   - the signature verifies against the committed `release-key.pub`;
   - the binary's `version` output shows the real key;
   - `make selfupdate-e2e` passes: in Docker, against a fake GitHub, the
     previous published release updates itself to this candidate;
   - the draft release has every file in `dist/`.
5. **Publish**: the draft becomes the release. Every machine picks it up
   within the hour.

`ready` job: if `release-key.pub` isn't committed yet, the workflow warns
and releases nothing. If the key is there but the secret isn't, it fails.

**The repository is public**, so the updater needs no GitHub token. It reads
`releases/latest` and downloads assets by their public URLs, just as
reconcile-checks and sion-backup do.

## Updating itself

**When:** at start, then hourly (sion-backup's `updateCheckEvery`), plus
`agent-boot update`. A check that fails, nearly always because of the
network, is tried again after 5 minutes, then 10, 20 and 40, then hourly
again, so a passing DNS failure doesn't cost a whole hour. An update never interrupts a request in progress. It
waits until the request has been handled and its result reported.

**How**, in reconcile-checks' order (`foundation/selfupdate`, copied):

1. Ask GitHub for the latest release. Refuse drafts and pre-releases.
2. Accept only a strict `vX.Y.Z` newer than the running version and not on
   the local refused list. A development build (`git describe` output, never
   a strict version) never updates.
3. Check that `~/.local/bin` is writable by creating a file there.
4. Download to `agent-boot.new` beside the binary, hashing as it streams.
5. **Verify** the SHA-256 against `SHA256SUMS`, and `SHA256SUMS` against its
   Ed25519 signature, using the public key compiled into the running binary.
6. **Smoke test**: `agent-boot.new version` must print the expected version.
7. **Swap**: rename the current binary to `.old`, then `.new` into its
   place. If the second rename fails, undo the first.
8. **Restart by exiting with code 75.** systemd (`Restart=always`) starts the
   new binary. This is sion-backup's daemon pattern. A daemon has a service
   manager, so it doesn't re-exec itself.

Sessions keep running throughout, because they aren't in the unit's cgroup.

**Probation and rollback** (sion-backup#22): the new version is on probation
until it has loaded its config, answered its own `/healthz`, finished an
inventory scan and, when eumaeus is on and the machine enrolled, made its
first heartbeat (bounded at 15 seconds). Whatever eumaeus answers, even
nothing, the version passes, so an eumaeus outage doesn't roll back every
machine; what the heartbeat proves is that the new client code ran. The check
runs **before anything else is wired up**, so a version that crashes during
wiring still gets rolled back. After three failed starts, the program checks
that `.old` still runs, swaps back, adds the version to `.refused`, and
starts the old version.

## The release signing key

A person makes it once, before the first release. Agents never touch it.

1. `make release-keygen` makes the Ed25519 pair and writes the private half
   to `secrets.env` (gitignored; its shape is documented in
   `secrets.env.example`). It refuses if a key is already there.
2. The person saves `secrets.env` in the password vault and commits
   `release-key.pub` by pull request.
3. `make release-send-secret` checks the two halves are one pair, then sets
   the `RELEASE_SIGNING_KEY` Actions secret.

## Uninstalling

`agent-boot uninstall` disables and removes the unit and the binary. It
keeps the config and the state (the token among it), says where they are,
and never stops running sessions. Revoking the machine is done on eumaeus.

## Testing it

`make selfupdate-e2e` runs every case in Docker, against a fake GitHub on a
network with no way out, with a throwaway key. The `update` command meets
every kind of broken release (wrong hash, truncated, unsigned, wrongly
signed, a pre-release, a draft, a downgrade, a folder it can't write). The
first run installs a downloaded release (`first-run`). The
daemon runs under `scripts/selfupdate-e2e/supervise`, which restarts it as
`Restart=always` does: it installs a good release, exits 75 and comes back
as it; and a release that crashes at every start is rolled back at the
fourth start and refused afterwards. The release workflow also runs the
previous published release against the candidate, signed with the real key.

## Open questions

- **A release that hangs instead of crashing.** Probation counts starts, so
  a release that starts and then hangs forever, without reaching its first
  `/healthz`, is never restarted and never rolled back: systemd sees a
  running service. reconcile-checks covers this with the old process
  watching the new one, which a daemon doesn't have. systemd's watchdog
  (`WatchdogSec` with `sd_notify`) would cover it. Worth adding, or is the
  smoke test plus probation enough for now?

- *Settled (2026-11-29):* every release is built for linux/amd64 and
  linux/arm64, and the arm64 binary carries the release key, checked by the
  release workflow. Only amd64 has run on a real machine so far.
- Should `agent-boot install` also do the enrollment, by taking the code as
  an argument?
- Probation passes once the first eumaeus heartbeat has been made, whatever
  eumaeus answered. Is that the right definition of "the new version works",
  or should a release that gets errors from a healthy eumaeus be rolled back?
