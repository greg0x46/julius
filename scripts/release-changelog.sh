#!/usr/bin/env bash
# Changelog commit of a release, used by the release job on `main`.
#
#   release-changelog.sh commit vX.Y.Z   adds the CHANGELOG.md section on top of
#       HEAD as `docs(changelog): vX.Y.Z` (local only) and prints the commit to
#       release. Sections of unreleased versions that do not match the commits being
#       released are replaced; if the section already matches, HEAD is printed.
#   release-changelog.sh push COMMIT     pushes COMMIT to `main` (never forced) and
#       prints "pushed".
#
# Both print nothing and succeed when `main` has moved on: the run of the newer
# push releases everything. Re-running a job whose changelog commit was pushed
# but not published reuses that commit.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
usage() { echo "usage: $0 commit vX.Y.Z | push COMMIT" >&2; exit 2; }

main_tip() {
  git fetch -q origin +refs/heads/main:refs/remotes/origin/main || return 1
  git rev-parse refs/remotes/origin/main
}
# Removes the sections above the newest released (tagged) version.
drop_unreleased() {
  local file version
  file="$(git rev-parse --show-toplevel)/CHANGELOG.md"
  while version=$("$here/changelog-section.sh" --latest 2>/dev/null) \
    && ! git rev-parse -q --verify "refs/tags/$version" >/dev/null; do
    awk -v v="$version" '/^## / { skip = ($2 == v) } !skip' "$file" >"$file.tmp"
    mv "$file.tmp" "$file"
  done
}
superseded() { echo "main moved to $1; the run of that push will release" >&2; exit 0; }

case "${1:-}" in
  commit)
    (($# == 2)) || usage
    subject="docs(changelog): $2"
    head=$(git rev-parse HEAD)
    tip=$(main_tip)
    if [[ "$tip" != "$head" ]]; then
      [[ "$(git log -1 --format='%P %s' "$tip")" == "$head $subject" ]] || superseded "$tip"
      git checkout -q --detach "$tip"
    fi
    notes=$("$here/next-version.sh" --notes)
    latest=$("$here/changelog-section.sh" --latest 2>/dev/null || true)
    if [[ "$latest" != "$2" || "$("$here/changelog-section.sh" "$2" 2>/dev/null || true)" != "$notes" ]]; then
      drop_unreleased
      "$here/update-changelog.sh" "$2" >&2
    fi
    if [[ -n "$(git status --porcelain -- CHANGELOG.md)" ]]; then
      git add CHANGELOG.md
      git commit -q -m "$subject"
    fi
    git rev-parse HEAD
    ;;
  push)
    (($# == 2)) || usage
    if ! git push -q origin "$2:refs/heads/main"; then
      tip=$(main_tip)
      # Rejected although main did not move (e.g. a ruleset): a real failure.
      if git merge-base --is-ancestor "$tip" "$2"; then exit 1; fi
      superseded "$tip"
    fi
    echo pushed
    ;;
  *) usage ;;
esac
