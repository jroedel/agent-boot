#!/usr/bin/env bash
#
# install.sh — put agent-boot on this machine and start it as a systemd user
# service (docs/08-install-update-and-releases.md, "Installing").
#
# Run it as the person who uses Claude Code here, never with sudo:
#
#     deploy/linux/install.sh                    # the latest release from GitHub
#     deploy/linux/install.sh --binary ./dist/agent-boot-linux-amd64
#     deploy/linux/install.sh --no-service       # install the program only
#
# After the first install, nothing here is needed again: the program updates
# itself within the hour of every release.
#
# WHAT IT DOES NOT DO
#
# It does not enroll the machine with eumaeus: that takes a one-time code,
# which belongs to whoever is standing here (`agent-boot enroll <code>`, once
# eumaeus serves its side). It does not overwrite an existing config.

set -euo pipefail

REPO="jroedel/agent-boot"
BINARY=""
PREFIX="${HOME}/.local/bin"
NO_SERVICE=0

HERE="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$HERE/../.." && pwd)"

while [ $# -gt 0 ]; do
  case "$1" in
    --binary)     BINARY="$2"; shift 2 ;;
    --prefix)     PREFIX="$2"; shift 2 ;;
    --no-service) NO_SERVICE=1; shift ;;
    -h|--help)    sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *)            echo "install.sh: unknown option $1" >&2; exit 2 ;;
  esac
done

say()  { printf '==> %s\n' "$*"; }
note() { printf '    %s\n' "$*"; }
warn() { printf 'install.sh: %s\n' "$*" >&2; }

# Never as root: the service is the user's, and so are the sessions it starts.
if [ "$(id -u)" -eq 0 ]; then
  warn "run this as the person who uses Claude Code here, not as root or with sudo."
  exit 1
fi

INSTALLED="${PREFIX}/agent-boot"

case "$(uname -m)" in
  x86_64)        ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *)             warn "unknown architecture $(uname -m)"; exit 1 ;;
esac

ASSET="agent-boot-linux-${ARCH}"

# ---------------------------------------------------------------------------
# 1. The program
# ---------------------------------------------------------------------------

if [ -z "$BINARY" ]; then
  say "Downloading the latest release of ${ASSET}"

  WORK="$(mktemp -d)"
  trap 'rm -rf "$WORK"' EXIT

  base="https://github.com/${REPO}/releases/latest/download"
  curl -fsSL --retry 3 -o "$WORK/$ASSET" "$base/$ASSET"
  curl -fsSL --retry 3 -o "$WORK/SHA256SUMS" "$base/SHA256SUMS"

  # The hash, here. The signature is checked by the program itself on every
  # update after this one; a first install from GitHub over HTTPS trusts
  # GitHub, as downloading any release does.
  (cd "$WORK" && grep " ${ASSET}\$" SHA256SUMS | sha256sum -c --quiet -) || {
    warn "the download doesn't match SHA256SUMS; nothing was installed."
    exit 1
  }

  BINARY="$WORK/$ASSET"
fi

if [ ! -f "$BINARY" ]; then
  warn "there is no binary at $BINARY"
  exit 1
fi

mkdir -p "$PREFIX"
install -m 0755 "$BINARY" "$INSTALLED"
say "Installed $("$INSTALLED" version)"

case ":$PATH:" in
  *":$PREFIX:"*) ;;
  *) note "NOTE: $PREFIX is not on your PATH" ;;
esac

# ---------------------------------------------------------------------------
# 2. The config
# ---------------------------------------------------------------------------

CONFIG_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/agent-boot"
CONFIG="$CONFIG_DIR/config.toml"
EXAMPLE="$REPO_ROOT/deploy/config.example.toml"

if [ -f "$CONFIG" ]; then
  note "keeping the config at $CONFIG"
elif [ -f "$EXAMPLE" ]; then
  mkdir -p "$CONFIG_DIR"
  install -m 0600 "$EXAMPLE" "$CONFIG"
  say "Wrote $CONFIG from the example"
  note "set roots and machine_name in it, then: systemctl --user restart agent-boot"
else
  warn "no config at $CONFIG and no example beside this script; copy deploy/config.example.toml there."
fi

# ---------------------------------------------------------------------------
# 3. What the sessions will need
# ---------------------------------------------------------------------------

for tool in tmux claude; do
  if ! command -v "$tool" >/dev/null; then
    warn "$tool is not installed (or not on PATH); agent-boot can't start sessions without it."
  fi
done

# ---------------------------------------------------------------------------
# 4. The service
# ---------------------------------------------------------------------------

if [ "$NO_SERVICE" -eq 1 ]; then
  say "Done (no service installed)."
  exit 0
fi

UNIT_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
mkdir -p "$UNIT_DIR"

# Rewritten rather than copied (sion-backup's installer): the shipped unit
# says %h/.local/bin/agent-boot, which is right for the default prefix and
# wrong for every other one.
sed "s|^ExecStart=.*|ExecStart=${INSTALLED} daemon|" \
  "$REPO_ROOT/deploy/systemd/agent-boot.service" > "$UNIT_DIR/agent-boot.service"
chmod 0644 "$UNIT_DIR/agent-boot.service"

systemctl --user daemon-reload
systemctl --user enable agent-boot >/dev/null
systemctl --user restart agent-boot
say "Started the agent-boot user service"
note "logs: journalctl --user -u agent-boot -f"

# Without lingering, the user's systemd manager stops when the last login
# ends, and this machine stops answering the phone with it (docs/08).
ACCOUNT="$(id -un)"
if ! loginctl show-user "$ACCOUNT" 2>/dev/null | grep -q '^Linger=yes'; then
  note "enabling lingering so it runs when nobody is logged in"

  if ! loginctl enable-linger "$ACCOUNT" 2>/dev/null; then
    warn "could not enable lingering for ${ACCOUNT}. Until somebody with root runs"
    warn ""
    warn "    sudo loginctl enable-linger ${ACCOUNT}"
    warn ""
    warn "agent-boot stops whenever nobody is logged in."
  fi
fi

say "Done."
