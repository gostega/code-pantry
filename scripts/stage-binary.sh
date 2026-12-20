#!/usr/bin/env bash
# Stage the stamped binary into the pantry, so the shelf holds its own reader.
#
# The maintainer, 2026-08-30, on why the pantry should hold its own installer:
#
#   "part of a full bootstrap (e.g. from a bootstrap drive, after full loss of
#    all other devices) would naturally include wanting to keep a register of
#    critical items and propagate again."
#
# That is the stronger argument, and it is the recorded one: the point is not
# merely that the binary died with the machine, but that a bootstrap drive
# should carry the register AND the means to spread it again.
#
# This script copies bytes and prints a YAML fragment. It does NOT write
# inventory.yaml — that file is the curated decision record and nothing in this
# program writes it (docs/adr/0003, AGENTS.md principle 1).
set -euo pipefail

PANTRY="${1:-}"
BIN="${2:?binary path required}"
VERSION="${3:?version required}"

if [[ -z $PANTRY ]]; then
  echo "note: no PANTRY given — nothing staged."
  echo "      make stage PANTRY=<your pantry base>, e.g. make stage PANTRY=/srv/pantry"
  exit 0
fi

if [[ ! -d $PANTRY ]]; then
  echo "note: no pantry at $PANTRY — nothing staged."
  echo "      run 'code-pantry -base $PANTRY init' first, then 'make stage'."
  exit 0
fi

DEST_DIR="$PANTRY/critical-assets/code-pantry"
DEST="$DEST_DIR/code-pantry-$VERSION"

if [[ ! -w $PANTRY ]]; then
  echo "note: $PANTRY is not writable — nothing staged."
  exit 0
fi

mkdir -p "$DEST_DIR"
install -m 755 "$BIN" "$DEST"
ln -sfn "code-pantry-$VERSION" "$DEST_DIR/code-pantry-latest"

SUM=$(sha256sum "$DEST" | cut -d' ' -f1)
SIZE=$(stat -c %s "$DEST")

echo "staged $VERSION into the pantry:"
echo "  $DEST"
echo "  $(numfmt --to=iec --suffix=B "$SIZE" 2>/dev/null || echo "$SIZE bytes"), sha256 ${SUM:0:16}…"
echo
echo "critical-assets, because a static binary you cannot rebuild without a Go"
echo "toolchain is exactly the thing an offline machine cannot make again."
echo
echo "The ledger will pick the bytes up on the next scan. To have the INVENTORY"
echo "claim it — which is what makes it survive a mirror policy rather than"
echo "showing up as an unreviewed discovery — paste this under 'assets:' in"
echo "inventory.yaml. code-pantry does not write that file for you:"
echo
cat <<YAML
  - name: code-pantry
    kind: release
    driver: raw
    group: infra/pantry
    storage_class: critical_assets
    bootstrap_role: essential
    recoverability: not_recoverable_offline
    priority: critical
    labels: [bootstrap]
    source:
      url: https://github.com/gostega/code-pantry
    notes: >
      The pantry's own reader, staged by 'make install'. Kept here so a
      bootstrap drive carries both the register and the means to propagate it
      again after total loss. Static, no cgo — it runs on a rescue ISO.
YAML
