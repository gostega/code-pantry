#!/usr/bin/env bash
# next-rc.sh [rev]: print the release-candidate tag <rev> (default HEAD) should
# get, or nothing when it needs none. .github/workflows/release.yml runs it
# after every push to main that passes CI, so the newest rc is always main.
#
# - Nothing for a commit that already has a version tag, or one a later tagged
#   commit already contains: runs finish out of order, and the newest rc must
#   never go backwards.
# - Nothing for a release cut ("CHANGELOG: cut v…" or the merge that brings one
#   in), or when nothing but CHANGELOG.md has changed since the last release.
#   A cut that overtook a merge still in CI does get one: that merge's run was
#   cancelled, so this is the only rc its change will have.
# - The version is the next one after the last release reachable from <rev>:
#   a minor bump if any commit since then carries "Changelog: added", a patch
#   bump otherwise, so a feature moves the rc line to the next minor.
# - N continues from the highest rc of that version already tagged.
set -euo pipefail
# grep >/dev/null, never grep -q, after a pipe: -q exits at the first match,
# the writer can die of SIGPIPE, and pipefail turns that into "no match".
rev=${1:-HEAD}

if git tag --points-at "$rev" | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+(-rc[0-9]+)?$' >/dev/null; then
  exit 0
fi
if git tag --contains "$rev" --list 'v*' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+(-rc[0-9]+)?$' >/dev/null; then
  exit 0
fi
if git log -1 --format=%s "$rev" | grep -E '^CHANGELOG: cut v|^Merge release v' >/dev/null; then
  newest=$(git describe --tags --abbrev=0 --match 'v[0-9]*' "$rev" 2>/dev/null || true)
  if [ -z "$newest" ] || [ -z "$(git diff --name-only "$newest" "$rev" -- . ':!CHANGELOG.md')" ]; then
    exit 0
  fi
fi

# The highest release merged into <rev>, the same one scripts/changelog.sh
# counts from. Before the first release, v0.0.0.
last=$(git tag --merged "$rev" --list 'v*' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -1 || true)
if [ -n "$last" ] && [ -z "$(git diff --name-only "$last" "$rev" -- . ':!CHANGELOG.md')" ]; then
  exit 0
fi
# Before the first release there is no tag to count from: everything up to
# <rev> is the change, measured from v0.0.0.
range="${last:+$last..}$rev"
last=${last:-v0.0.0}
IFS=. read -r major minor patch <<<"${last#v}"
if git log --format='%(trailers:key=Changelog,valueonly)' "$range" | grep -ix 'added' >/dev/null; then
  next="v$major.$((minor + 1)).0"
else
  next="v$major.$minor.$((patch + 1))"
fi
n=$(git tag -l "$next-rc*" | sed -n "s/^$next-rc\([0-9][0-9]*\)$/\1/p" | sort -n | tail -1)
echo "$next-rc$((${n:-0} + 1))"
