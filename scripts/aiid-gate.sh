#!/usr/bin/env bash
# aiid-gate.sh <AIID> — is the decision this task waits on still outstanding?
#
# A task that says "BLOCKED on AIID11" is making a claim about a record it
# cannot see. This asks. Run it before starting such a task rather than
# trusting the sentence in the task file, which was true when it was written.
#
#   exit 0  the blocker is CLOSED — go ahead
#   exit 1  the blocker is still OPEN — do not start; the answer is not in yet
#   exit 2  could not tell (unreachable, no seam, ambiguous ref, unknown AIID)
#
# "Could not tell" is deliberately NOT "go ahead". On 2026-08-30 prod announced
# v0.9.0 while serving a build with no seam at all, and a verifier reading a
# different instance concluded our real action items did not exist. Both would
# have produced a confident wrong answer from a check that trusted what it was
# told. So: probe for the capability, never infer it from a version string.
set -uo pipefail

AIID="${1:-}"
[ -n "$AIID" ] || { echo "usage: $(basename "$0") <AIID>   e.g. AIID11" >&2; exit 2; }

# Which SimpleMeeting to ask. There is no default: a guessed instance is how a
# lookup ends up answering "not found" for a record that exists.
if [ -z "${SIMPLEMEETING_URL:-}" ]; then
  echo "SIMPLEMEETING_URL is not set: point it at the SimpleMeeting instance to ask" >&2
  exit 2
fi
export SIMPLEMEETING_URL
SMQUERY="${SMQUERY:-$(command -v smquery || true)}"

if [ -z "$SMQUERY" ] || [ ! -x "$SMQUERY" ]; then
  cat >&2 <<EOF
smquery not found. Build it from the SimpleMeeting source (cmd/smquery), then
re-run with SMQUERY=<path to it>, or put it on PATH.
EOF
  exit 2
fi

# Which instance is this, and does it even have the seam? Prod and dev hold
# different corpora — a lookup against the wrong one answers "not found" for a
# record that exists, which is exactly how this went wrong before.
where=$("$SMQUERY" where -url "$SIMPLEMEETING_URL" 2>/dev/null)
if [ $? -ne 0 ] || [ -z "$where" ]; then
  echo "cannot reach a SimpleMeeting with the seam at $SIMPLEMEETING_URL" >&2
  exit 2
fi
echo "instance: $where" >&2

# Resolve the slug now rather than hard-coding it: refs are always qualified,
# and slugs stay short (4 chars, 6 at most) — CODEPANTRY became CP within a day
# of being introduced, so any slug written into a file here would already be
# stale.
slug=$("$SMQUERY" series list -url "$SIMPLEMEETING_URL" 2>/dev/null | python3 -c '
import sys, json
try:
    for s in json.load(sys.stdin):
        if s.get("name") == "code-pantry" and s.get("slug"):
            print(s["slug"]); break
except Exception:
    pass
')
if [ -z "$slug" ]; then
  echo "no slug for series code-pantry on $SIMPLEMEETING_URL — cannot qualify $AIID," >&2
  echo "and a bare AIID is ambiguous across series. Refusing to guess." >&2
  exit 2
fi

ref="$slug:$AIID"
"$SMQUERY" lookup "$ref" -open -url "$SIMPLEMEETING_URL" >/dev/null 2>&1
case $? in
  0) echo "$ref is OPEN — still blocked. Do not start; the maintainer has not answered." >&2; exit 1 ;;
  5) echo "$ref is closed — unblocked." >&2; exit 0 ;;
  1) echo "$ref not found on this instance. Check SIMPLEMEETING_URL names the right instance." >&2; exit 2 ;;
  2) echo "$ref is ambiguous across series." >&2; exit 2 ;;
  *) echo "$ref could not be resolved ($SIMPLEMEETING_URL)." >&2; exit 2 ;;
esac
