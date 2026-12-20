#!/usr/bin/env bash
# Check every non-merge commit in BASE..HEAD for a DCO sign-off and a
# Conventional Commits subject. Bot-authored commits (dependabot,
# github-actions) are skipped — they can't sign off.
#
# SKIP_DCO=1 checks subjects only. The workflow sets it on release-please
# branches: release-please runs with RELEASE_PLEASE_PAT, so its commits are
# authored as the token's owner, without a sign-off.
set -euo pipefail

base="${1:?usage: check-commits.sh <base> <head>}"
head="${2:?usage: check-commits.sh <base> <head>}"

types='feat|fix|docs|style|refactor|perf|test|build|ci|chore|revert'
pattern="^(${types})(\([a-z0-9._/-]+\))?!?: .+"

skip_dco="${SKIP_DCO:-0}"

fail=0
for sha in $(git rev-list --no-merges "${base}..${head}"); do
  author_email=$(git log -1 --format='%ae' "$sha")
  author_name=$(git log -1 --format='%an' "$sha")
  subject=$(git log -1 --format='%s' "$sha")
  short=$(git rev-parse --short "$sha")

  if [[ "$author_email" == *"[bot]"* ]]; then
    echo "skip  $short  (bot) $subject"
    continue
  fi

  bad=0
  if ! [[ "$subject" =~ $pattern ]]; then
    echo "FAIL  $short  not a Conventional Commit: $subject"
    bad=1
  fi
  body=$(git log -1 --format='%B' "$sha")
  if [[ "$skip_dco" != 1 ]] && ! grep -qF "Signed-off-by: ${author_name} <${author_email}>" <<<"$body"; then
    echo "FAIL  $short  missing 'Signed-off-by: ${author_name} <${author_email}>' (commit with -s)"
    bad=1
  fi

  if [[ $bad -eq 0 ]]; then
    echo "ok    $short  $subject"
  else
    fail=1
  fi
done

if [[ $fail -ne 0 ]]; then
  echo
  echo "Fix with: git rebase --signoff, then reword any subjects. See CONTRIBUTING.md."
fi
exit "$fail"
