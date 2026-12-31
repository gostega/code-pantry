#!/usr/bin/env bash
# Install or remove what notices that a drive which should always be connected
# is not, and says so on screen.
#
# A SEPARATE make target, like install-timer and install-attach: installing a
# tool must never quietly start something running. It needs no root. A drive
# going away is noticed at once, by a unit that belongs to its mount; the timer
# is for one that was never there, and for anything that goes unnoticed.
set -euo pipefail

USAGE="usage: install-connected.sh install <binary> <inventory> [settings] | uninstall"
MODE="${1:?$USAGE}"
UNIT_DIR="${HOME:?}/.config/systemd/user"
UNIT="code-pantry-connected"

# quote makes a path one word of an ExecStart line.
quote() {
  local s="$1"
  s="${s//\\/\\\\}"; s="${s//\"/\\\"}"; s="${s//%/%%}"; s="${s//\$/\$\$}"
  printf '"%s"' "$s"
}

case "$MODE" in
  install)
    BIN="${2:?$USAGE}"
    INVENTORY="${3:-}"
    SETTINGS="${4:-}"
    if [[ ! -x $BIN ]]; then
      echo "no binary at $BIN — run 'make install' first" >&2
      exit 1
    fi
    if [[ -z $INVENTORY || ! -f $INVENTORY ]]; then
      echo "say which inventory to use: make install-connected INVENTORY=/path/to/inventory.yaml" >&2
      exit 1
    fi
    CMD="$(quote "$(realpath -s "$BIN")") -inventory $(quote "$(realpath -s "$INVENTORY")")"
    if [[ -n $SETTINGS ]]; then
      [[ -f $SETTINGS ]] || { echo "no settings file at $SETTINGS" >&2; exit 1; }
      CMD+=" -config $(quote "$(realpath -s "$SETTINGS")")"
    fi
    mkdir -p "$UNIT_DIR"
    cat > "$UNIT_DIR/$UNIT.service" <<UNITFILE
[Unit]
Description=code-pantry — check the drives that should always be connected
Documentation=https://github.com/gostega/code-pantry
# systemd stops starting a unit that is started often, and a drive on a loose
# cable does that. The last loss is the one that matters.
StartLimitIntervalSec=0

[Service]
Type=oneshot
# It looks, says what it found, and exits: 2 when a drive is missing, which also
# shows this unit as failed. It writes nothing to any drive.
ExecStart=$CMD connected -notify
StandardInput=null
UNITFILE

    cat > "$UNIT_DIR/$UNIT.timer" <<UNITFILE
[Unit]
Description=code-pantry — check the drives that should always be connected

[Timer]
# A minute after login, when the desktop has mounted what it is going to mount.
OnStartupSec=1min
OnUnitActiveSec=15min

[Install]
WantedBy=timers.target
UNITFILE

    echo "wrote $UNIT_DIR/$UNIT.{service,timer}"
    echo
    echo "It is not running yet:"
    echo "  systemctl --user daemon-reload"
    echo "  systemctl --user enable --now $UNIT.timer"
    echo
    echo "Then say which drives it is about, for each one:"
    echo "  code-pantry target set -always-connected /media/you/DRIVE"
    ;;

  uninstall)
    systemctl --user disable --now "$UNIT.timer" 2>/dev/null || true
    rm -f "${UNIT_DIR:?}/${UNIT:?}.service" "${UNIT_DIR:?}/${UNIT:?}.timer"
    # what makes a returning drive start the check, for this login session
    if [[ -n ${XDG_RUNTIME_DIR:-} ]]; then
      rm -f "$XDG_RUNTIME_DIR"/systemd/user/*.mount.wants/"${UNIT:?}.service"
    fi
    systemctl --user daemon-reload 2>/dev/null || true
    echo "removed $UNIT_DIR/$UNIT.{service,timer} — no more alerts on screen"
    echo "Runs still report a missing drive, until: code-pantry target set -always-connected=false <drive>"
    ;;

  *)
    echo "$USAGE" >&2
    exit 2
    ;;
esac
