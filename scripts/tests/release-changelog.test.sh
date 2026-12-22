#!/usr/bin/env bash
# scripts/release-changelog.sh against a throwaway bare remote: the changelog commit reaches main, never by force,
# and a run that lost the race to a newer push releases nothing.
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
setup
RC_SH="$SCRIPTS/release-changelog.sh"
export CHANGELOG_DATE=2026-10-11

# A remote whose main has v0.3.0 plus one unreleased feature; the cwd is a detached clone, like the CI checkout.
scenario() {
  new_repo "$T/dev"
  c "feat: first"
  printf '# Changelog\n' >CHANGELOG.md; git add CHANGELOG.md; git commit -q -m "docs: changelog"
  git tag v0.3.0
  c "feat: one"
  rm -rf "$T/remote.git" "$T/ci"
  git clone -q --bare "$T/dev" "$T/remote.git"
  git remote add origin "$T/remote.git"
  ci_clone
}
ci_clone() { cd "$T"; rm -rf "$T/ci"; git clone -q "$T/remote.git" "$T/ci"; cd "$T/ci"; git checkout -q --detach; }
remote_main() { git -C "$T/remote.git" rev-parse main; }
push_newer() { (cd "$T/dev"; c "fix: newer"; git push -q origin main); }

section "changelog is committed and pushed to main"
scenario; tested=$(head_sha)
run "$RC_SH" commit v0.4.0
eq "commit succeeds" 0 "$RC"
eq "prints the commit to release" "$(head_sha)" "$OUT"
eq "one commit on top of the tested one" "$tested docs(changelog): v0.4.0" "$(git log -1 --format='%P %s')"
eq "it changes only CHANGELOG.md" "CHANGELOG.md" "$(git show --format= --name-only HEAD)"
eq "main is untouched until push" "$tested" "$(remote_main)"
eq "the version does not change with the changelog commit" "v0.4.0" "$("$SCRIPTS/next-version.sh")"
released="$OUT"
run "$RC_SH" push "$(head_sha)"
eq "push reports success" "pushed" "$OUT"
eq "main has the changelog commit" "$released" "$(remote_main)"

section "re-running a job that pushed but did not publish"
git checkout -q --detach "$tested"
run "$RC_SH" commit v0.4.0
eq "reuses the pushed commit" "$released" "$OUT"
run "$RC_SH" push "$(head_sha)"
eq "push is a no-op success" "pushed" "$OUT"

section "a section already committed is kept"
ci_clone
run "$RC_SH" commit v0.4.0
eq "releases HEAD itself" "$released" "$OUT"

section "main moved before the changelog commit"
scenario; push_newer
run "$RC_SH" commit v0.4.0
eq "succeeds" 0 "$RC"
eq "prints nothing" "" "$OUT"

section "main moved during the build"
scenario
"$RC_SH" commit v0.4.0 >/dev/null
push_newer; newer=$(remote_main)
run "$RC_SH" push "$(head_sha)"
eq "succeeds" 0 "$RC"
eq "does not report a push" "" "$OUT"
eq "the newer push is not overwritten" "$newer" "$(remote_main)"

section "a push refused for another reason fails"
scenario
"$RC_SH" commit v0.4.0 >/dev/null
printf '#!/bin/sh\nexit 1\n' >"$T/remote.git/hooks/pre-receive"; chmod +x "$T/remote.git/hooks/pre-receive"
run "$RC_SH" push "$(head_sha)"
eq "fails" 1 "$RC"

section "a commit landing after an unpublished section is not lost from the notes"
scenario
"$RC_SH" commit v0.4.0 >/dev/null 2>&1; "$RC_SH" push "$(head_sha)" >/dev/null
c "fix: two"; git push -q origin HEAD:main
run "$RC_SH" commit v0.4.0
eq "succeeds" 0 "$RC"
eq "the section lists every released commit" "$("$SCRIPTS/next-version.sh" --notes)" "$("$SCRIPTS/changelog-section.sh" v0.4.0)"
has "including the late fix" "- Two" "$(cat CHANGELOG.md)"
eq "one section for the version" 1 "$(grep -c '^## v0.4.0' CHANGELOG.md)"

section "a bigger bump replaces the section of a version that was never published"
scenario
"$RC_SH" commit v0.4.0 >/dev/null 2>&1; git tag v0.4.0
c "fix: small"; git push -q origin HEAD:main
"$RC_SH" commit v0.4.1 >/dev/null 2>&1; "$RC_SH" push "$(head_sha)" >/dev/null
c "feat: big"; git push -q origin HEAD:main
run "$RC_SH" commit v0.5.0
eq "succeeds" 0 "$RC"
eq "v0.4.1 is gone, the released v0.4.0 stays" "## v0.5.0 — 2026-10-11|## v0.4.0 — 2026-10-11|" "$(grep '^## ' CHANGELOG.md | tr '\n' '|')"
has "the small fix is in v0.5.0" "- Small" "$("$SCRIPTS/changelog-section.sh" v0.5.0)"

section "only the given commit is pushed, and only CHANGELOG.md is committed"
scenario
echo junk >junk.txt
"$RC_SH" commit v0.4.0 >/dev/null 2>&1; wanted=$(head_sha)
eq "untracked files stay out" "CHANGELOG.md" "$(git show --format= --name-only HEAD)"
c "chore: made during the build"
run "$RC_SH" push "$wanted"
eq "later commits stay out of main" "$wanted" "$(remote_main)"

section "unreachable remote"
scenario; git remote set-url origin "$T/nope.git"
run "$RC_SH" commit v0.4.0
ok "commit fails" test "$RC" -ne 0

section "usage"
run "$RC_SH" push; eq "push without commit" 2 "$RC"
run "$RC_SH"; eq "no argument" 2 "$RC"
run "$RC_SH" commit; eq "commit without version" 2 "$RC"
finish
