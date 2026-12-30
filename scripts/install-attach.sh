#!/usr/bin/env bash
# Install or remove what runs `code-pantry attach` when a drive is plugged in.
#
# A SEPARATE make target from `install`, like install-timer and for the same
# reason: installing a tool must never quietly have it write to every marked
# drive that is plugged in. Two pieces are needed, and this writes only the one
# that belongs to you. The udev rule needs root, so that command is printed.
set -euo pipefail

USAGE="usage: install-attach.sh install <binary> <inventory> [settings] | uninstall"
MODE="${1:?$USAGE}"
UNIT_DIR="${HOME:?}/.config/systemd/user"
UNIT="code-pantry-attach@.service"
RULE="90-code-pantry.rules"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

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
      echo "say which inventory to use: make install-attach INVENTORY=/path/to/inventory.yaml" >&2
      exit 1
    fi
    CMD="$(quote "$(realpath -s "$BIN")") -inventory $(quote "$(realpath -s "$INVENTORY")")"
    if [[ -n $SETTINGS ]]; then
      [[ -f $SETTINGS ]] || { echo "no settings file at $SETTINGS" >&2; exit 1; }
      CMD+=" -config $(quote "$(realpath -s "$SETTINGS")")"
    fi
    mkdir -p "$UNIT_DIR"
    cat > "$UNIT_DIR/$UNIT" <<UNITFILE
[Unit]
Description=code-pantry — see to the drive on /dev/%i
Documentation=https://github.com/gostega/code-pantry

[Service]
Type=oneshot
# It waits for the drive to be mounted, does what the drive's own marker says,
# and exits. A drive with no marker gets one line in the log. It never reads
# from a terminal: there is none (docs/adr/0010).
ExecStart=$CMD attach -notify /dev/%i
StandardInput=null
Nice=10
UNITFILE

    echo "wrote $UNIT_DIR/$UNIT"
    echo
    echo "Nothing happens on plug-in yet. The part that notices a drive needs root:"
    echo "  systemctl --user daemon-reload"
    echo "  sudo install -m 644 '$HERE/packaging/$RULE' /etc/udev/rules.d/"
    echo "  sudo udevadm control --reload"
    echo
    echo "From then on a drive in mode auto is filled when it is plugged in, and a hard"
    echo "mirror among them loses whatever its policy does not call for. To see how each"
    echo "is set:  code-pantry targets"
    ;;

  uninstall)
    rm -f "${UNIT_DIR:?}/${UNIT:?}"
    systemctl --user daemon-reload 2>/dev/null || true
    echo "removed $UNIT_DIR/$UNIT — nothing runs on plug-in any more"
    echo "The rule does nothing without it. To take that away too, delete"
    echo "/etc/udev/rules.d/$RULE as root and run: sudo udevadm control --reload"
    ;;

  *)
    echo "$USAGE" >&2
    exit 2
    ;;
esac
