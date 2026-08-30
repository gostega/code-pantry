#!/usr/bin/env bash
# Install or remove a systemd USER timer that runs a nightly scan.
#
# This is a SEPARATE make target from `install`, deliberately. Installing a tool
# must never quietly enrol the machine in a nightly job — you should have to ask
# for that. spec.md §12 keeps scheduling with the OS for the same reason ADR-0009
# keeps attach detection there: "systemd timers do that. The OS is better at it."
#
# A user timer rather than a system one: no sudo, and it runs as the person who
# owns the pantry, which is who has permission to read it.
set -euo pipefail

MODE="${1:?usage: install-timer.sh install <binary> | uninstall}"
UNIT_DIR="$HOME/.config/systemd/user"

case "$MODE" in
  install)
    BIN="${2:?binary path required}"
    if [[ ! -x $BIN ]]; then
      echo "no binary at $BIN — run 'make install' first" >&2
      exit 1
    fi
    mkdir -p "$UNIT_DIR"

    cat > "$UNIT_DIR/code-pantry-scan.service" <<UNIT
[Unit]
Description=code-pantry — scan the shelf and refresh the ledger
Documentation=https://github.com/gostega/code-pantry

[Service]
Type=oneshot
# No terminal here, and that is the point: code-pantry detects it and prints
# rather than drawing. If this ever hangs waiting for input, that is a bug in
# the tool, not in this unit (docs/adr/0010).
ExecStart=$BIN scan
Nice=10
IOSchedulingClass=idle
UNIT

    cat > "$UNIT_DIR/code-pantry-scan.timer" <<UNIT
[Unit]
Description=Nightly code-pantry scan

[Timer]
OnCalendar=daily
# The pantry is usually a spinning disk full of large files; a fixed time means
# every machine wakes at once. Persistent catches up after the box was off.
RandomizedDelaySec=30m
Persistent=true

[Install]
WantedBy=timers.target
UNIT

    echo "wrote $UNIT_DIR/code-pantry-scan.{service,timer}"
    echo
    echo "It is not running yet. Nothing here starts anything for you:"
    echo "  systemctl --user daemon-reload"
    echo "  systemctl --user enable --now code-pantry-scan.timer"
    echo "  systemctl --user list-timers code-pantry-scan.timer"
    ;;

  uninstall)
    systemctl --user disable --now code-pantry-scan.timer 2>/dev/null || true
    rm -f "$UNIT_DIR/code-pantry-scan.service" "$UNIT_DIR/code-pantry-scan.timer"
    systemctl --user daemon-reload 2>/dev/null || true
    echo "removed the code-pantry timer units"
    ;;

  *)
    echo "usage: install-timer.sh install <binary> | uninstall" >&2
    exit 2
    ;;
esac
