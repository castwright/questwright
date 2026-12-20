#!/usr/bin/env bash
# Self-test for check-commits.sh: builds throwaway repos and checks which
# commit ranges pass and which fail. Run from anywhere; CI runs it before
# trusting the checker.
set -euo pipefail

checker="$(cd "$(dirname "$0")" && pwd)/check-commits.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

failures=0

# new_repo makes a repo with one base commit and prints nothing.
new_repo() {
  rm -rf "$tmp/repo"
  git init -q "$tmp/repo"
  git -C "$tmp/repo" config user.name "Test Person"
  git -C "$tmp/repo" config user.email "test@example.com"
  git -C "$tmp/repo" commit -q --allow-empty -s -m "chore: base"
}

# commit <subject> [git-commit flags...]
commit() {
  local subject=$1
  shift
  git -C "$tmp/repo" commit -q --allow-empty "$@" -m "$subject"
}

# expect <pass|fail> <name>: run the checker over base..HEAD.
expect() {
  local want=$1 name=$2 got
  if (cd "$tmp/repo" && "$checker" "$(git rev-list --max-parents=0 HEAD)" HEAD >/dev/null); then
    got=pass
  else
    got=fail
  fi
  if [[ "$got" == "$want" ]]; then
    echo "ok    $name"
  else
    echo "FAIL  $name: want $want, got $got"
    failures=$((failures + 1))
  fi
}

new_repo
commit "feat(game): add stream ruleset" -s
commit "fix: handle empty chat lines" -s
expect pass "signed conventional commits"

new_repo
commit "feat: add stream ruleset"
expect fail "missing sign-off"

new_repo
commit "Add stream ruleset" -s
expect fail "non-conventional subject"

new_repo
commit "feat!: drop password linking" -s
expect pass "breaking-change marker"

new_repo
commit "chore(deps): bump go-redis" --author "dependabot[bot] <49699333+dependabot[bot]@users.noreply.github.com>"
expect pass "bot commit skipped"

new_repo
commit "chore(main): release 0.1.0"
SKIP_DCO=1 expect pass "SKIP_DCO: unsigned release commit passes"

new_repo
commit "release 0.1.0"
SKIP_DCO=1 expect fail "SKIP_DCO: subject still checked"

new_repo
commit "Bad subject" -s
commit "feat: good one" -s
expect fail "one bad commit fails the range"

if [[ $failures -ne 0 ]]; then
  echo "$failures check-commits test(s) failed"
  exit 1
fi
echo "all check-commits tests passed"
