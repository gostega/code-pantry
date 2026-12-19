#!/usr/bin/env bash
# changelog.sh [<rev>] [--heading <text>]: the changelog for <rev> (default
# HEAD), generated from commit trailers since the last release. CI builds a
# pre-release's and a release's notes with it, so nobody compiles release
# notes by hand (house conventions §6; adapted from surfactor's changelog.sh).
# It lives in the repo because CI cannot depend on anyone's home directory.
#
#   scripts/changelog.sh v0.2.0-rc1                        an rc's notes
#   scripts/changelog.sh v0.2.0 --heading "v0.2.0 — 2027-01-10"   for CHANGELOG.md
#
# The range is <last release>..<rev>: the highest vX.Y.Z tag (no -rc) merged
# into <rev>, other than one on <rev> itself, so a release tagged on its rc's
# commit gets the same notes the rc had.
#
# Commits opt IN with trailers in their LAST paragraph (git parses no other):
#   Changelog: added|changed|fixed|removed|security   the section
#   Release-Note: <prose>                             overrides the subject
#   Upgrade: <what a promotion must do>               every entry says one
#
# A commit that touches nothing but release tooling (scripts/release-tooling.paths)
# is left out even with a trailer, and named on stderr: the notes are for
# someone running code-pantry, and how it is released is not a change they
# see.
#
# The Upgrade: line is never left as a TODO, because nobody edits these notes:
# "nothing to do" when every declared answer is that, otherwise each answer
# that is something, with its commit; and when no commit declared one, it says
# so rather than letting silence read as safety.
set -euo pipefail

rev=HEAD heading=
while [ $# -gt 0 ]; do
  case "$1" in
    --heading) heading=${2:?--heading needs text}; shift 2 ;;
    -*) echo "usage: changelog.sh [<rev>] [--heading <text>]" >&2; exit 2 ;;
    *) rev=$1; shift ;;
  esac
done

on_rev=$(git tag --points-at "$rev" | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' || true)
last=$(git tag --merged "$rev" --list 'v*' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' \
  | grep -vxF "${on_rev:-/}" | sort -V | tail -1 || true)
range="${last:+$last..}$rev"

# Release tooling only: every path the commit changed matches the list. Asked
# of trailered commits alone, since nothing else writes a line.
tooling=$(grep -vE '^[[:space:]]*(#|$)' "$(dirname -- "${BASH_SOURCE[0]}")/release-tooling.paths")
skip=
for c in $(git log --no-merges --format=%h "$range"); do
  [ -n "$(git log -1 --format='%(trailers:key=Changelog,valueonly)' "$c")" ] || continue
  rest=$(git diff-tree --root --no-commit-id --name-only -r "$c" | grep -vE -f <(printf '%s\n' "$tooling") || true)
  [ -n "$rest" ] || skip="$skip $c"
done
[ -z "$skip" ] || echo "changelog: left out as release tooling only (scripts/release-tooling.paths):$skip" >&2

# One record per commit, unit-separated, so a subject containing anything at
# all still parses: %x1f between fields, %x1d after each record.
fmt='%h%x1f%s%x1f%(trailers:key=Changelog,valueonly,separator=%x2c)%x1f%(trailers:key=Release-Note,valueonly,separator=%x20)%x1f%(trailers:key=Upgrade,valueonly,separator=%x1e)%x1d'

[ -z "$heading" ] || printf '## %s\n\n' "$heading"
git log --no-merges --reverse --format="$fmt" "$range" | awk -v range="$range" -v skip="$skip " '
BEGIN { RS="\x1d"; FS="\x1f" }
{
  sub(/^\n/, "", $0)
  if (NF < 4) next
  hash=$1; subj=$2; cat=tolower($3); note=$4; up=$5
  if (index(skip, " " hash " ")) next
  gsub(/^[ \t\n]+|[ \t\n]+$/, "", cat); gsub(/^[ \t\n]+|[ \t\n]+$/, "", note)
  gsub(/^[ \t\n]+|[ \t\n]+$/, "", up)
  if (up != "") {
    nu = split(up, us, "\x1e")
    for (i = 1; i <= nu; i++) {
      u = us[i]; gsub(/^[ \t\n]+|[ \t\n]+$/, "", u)
      if (u == "") continue
      nup++
      if (tolower(u) ~ /^nothing to do\.?$/) continue
      ups[nreal++] = u " (`" hash "`)"
    }
  }
  if (cat == "") next
  # Synonyms map onto the Keep a Changelog five; anything else passes through
  # capitalised rather than dropped, so a typo shows up instead of vanishing.
  if (cat ~ /^(add|added|feat|feature|new)$/)           sec="Added"
  else if (cat ~ /^(change|changed|improve|improved)$/) sec="Changed"
  else if (cat ~ /^(fix|fixed|bug|bugfix)$/)            sec="Fixed"
  else if (cat ~ /^(remove|removed|drop)$/)             sec="Removed"
  else if (cat ~ /^(security|sec)$/)                    sec="Security"
  else sec=toupper(substr(cat,1,1)) substr(cat,2)
  body[sec] = body[sec] "- " (note != "" ? note : subj) " (`" hash "`)\n"
  order[sec] = 1
  n++
}
END {
  if (n == 0) { print "No change a user would notice: no commit in " range " carries a `Changelog:` trailer."; print "" }
  split("Added Changed Fixed Removed Security", k, " ")
  # `in`, because reading order[k[i]] would create the key in awk.
  for (i = 1; i <= 5; i++) if (k[i] in order) { print "### " k[i]; print ""; printf "%s", body[k[i]]; print ""; delete order[k[i]] }
  for (s in order) { print "### " s; print ""; printf "%s", body[s]; print "" }
  if (nreal == 1) print "Upgrade: " ups[0]
  else if (nreal > 1) { print "Upgrade:"; print ""; for (i = 0; i < nreal; i++) print "- " ups[i] }
  else if (nup > 0) print "Upgrade: nothing to do"
  else print "Upgrade: not declared. No commit in " range " carries an `Upgrade:` trailer; read them before promoting."
}
'
