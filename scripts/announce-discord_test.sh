#!/usr/bin/env bash
# Test announce-discord.sh with stand-ins for curl and gh, so it needs no
# webhook, no secrets and no network.
#
#   scripts/announce-discord_test.sh
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }

mkdir "$work/bin"

# curl: logs its arguments and stdin, keeps the message, answers $STATUS.
cat > "$work/bin/curl" <<'EOF'
#!/usr/bin/env bash
echo "$*" >> "$WORK/args"
cat >> "$WORK/stdin"
while [ $# -gt 0 ]; do
  case "$1" in
    --output) out="$2"; shift ;;
    --data-binary) cp "${2#@}" "$WORK/sent.json"; shift ;;
  esac
  shift
done
[ "$STATUS" != timeout ] || exit 28
echo '{"message":"Unknown Webhook","token":"sekrit-token"}' > "$out"
printf '%s' "$STATUS"
EOF
cat > "$work/bin/gh" <<'EOF'
#!/usr/bin/env bash
echo "$*" >> "$WORK/gh"
cat "$WORK/release.json"
EOF
chmod +x "$work/bin/"*

# release <draft> <prerelease> <notes>
release() {
  jq -n --argjson draft "$1" --argjson pre "$2" --arg body "$3" \
    '{body: $body, url: "https://example.test/v1.2.3", isDraft: $draft, isPrerelease: $pre}' > "$work/release.json"
}

# run <webhook> <http status> <args...>: sets $rc and $log.
run() {
  local webhook="$1" status="$2"
  shift 2
  rm -f "$work/args" "$work/stdin" "$work/sent.json" "$work/gh"
  rc=0
  log="$(env -i PATH="$work/bin:$PATH" WORK="$work" STATUS="$status" \
    DISCORD_RELEASES_WEBHOOK="$webhook" "$here/announce-discord.sh" "$@" 2>&1)" || rc=$?
  ! grep -q sekrit <<<"$log" || fail "printed the webhook's secret: $log"
  if [ -e "$work/args" ] && grep -q sekrit "$work/args"; then
    fail "put the webhook's secret in curl's arguments"
  fi
}

hook="https://discord.com/api/webhooks/123/sekrit-token"
notes='## [1.2.3](https://example.test/compare) (2026-01-01)


### Features

* **ui:** show @everyone a "bigger" window ([#5](https://example.test/5)) ([3bd01ce](https://example.test/c/3bd01ce))
* **ui:** show @everyone a "bigger" window ([4ce12df](https://example.test/c/4ce12df))


### Bug Fixes

* stop guessing ([0a1b2c3](https://example.test/c/0a1b2c3))'
release false false "$notes"

run "" 200 post v1.2.3
[ "$rc" -eq 0 ] || fail "no webhook: exited $rc: $log"
[ ! -e "$work/args" ] || fail "no webhook: called Discord"
echo "ok: no webhook set -> skips"

run "https://example.test/sekrit" 200 post v1.2.3
[ "$rc" -ne 0 ] || fail "wrong address: should have failed"
[ ! -e "$work/args" ] || fail "wrong address: called it"
echo "ok: an address that isn't a Discord webhook -> refused"

run "$hook" 200 post v1.2.3
[ "$rc" -eq 0 ] || fail "post: exited $rc: $log"
grep -qxF "url = \"$hook?wait=true\"" "$work/stdin" || fail "post: wrong address"
[ "$(jq -r '.embeds[0].title' "$work/sent.json")" = "Questwright v1.2.3" ] || fail "post: wrong title"
[ "$(jq -c .allowed_mentions "$work/sent.json")" = '{"parse":[]}' ] || fail "post: could ping people"
want='• show @everyone a "bigger" window

[Release notes and downloads](https://example.test/v1.2.3)'
got="$(jq -r '.embeds[0].description' "$work/sent.json")"
[ "$got" = "$want" ] || fail "post: wrong text: $got"
echo "ok: a release -> title, its features and the link, no pings"

release false false "$(echo "### Features"; for i in $(seq 4500); do echo "* change number $i"; done)"
run "$hook" 200 post v1.2.3
[ "$rc" -eq 0 ] || fail "long notes: exited $rc: $log"
[ "$(jq '.embeds[0].description | length' "$work/sent.json")" -lt 4096 ] || fail "long notes: over Discord's limit"
jq -e '.embeds[0].description | endswith("…\n\n[Release notes and downloads](https://example.test/v1.2.3)")' "$work/sent.json" > /dev/null ||
  fail "long notes: lost the link"
echo "ok: very long notes -> cut, link kept"

release false false "$(sed '/^### Features/,/^### Bug/{/^### Bug/!d;}' <<<"$notes")"
run "$hook" 200 post v1.2.3
[ "$rc" -eq 0 ] || fail "fixes only: exited $rc: $log"
[ ! -e "$work/args" ] || fail "fixes only: announced it"
grep -q "no new features" <<<"$log" || fail "fixes only: didn't say why: $log"
echo "ok: a release with only fixes -> not announced"

for kind in "true false" "false true"; do
  # shellcheck disable=SC2086 # two words on purpose
  release $kind "$notes"
  run "$hook" 200 post v1.2.3
  [ "$rc" -eq 0 ] || fail "draft/pre-release: exited $rc: $log"
  [ ! -e "$work/args" ] || fail "draft/pre-release: announced it"
done
echo "ok: a draft or a pre-release -> not announced"

release false false "$notes"
run "$hook" 404 post v1.2.3
[ "$rc" -ne 0 ] || fail "refused: should have failed"
grep -q "HTTP 404): Unknown Webhook" <<<"$log" || fail "refused: unexpected error: $log"
echo "ok: Discord refuses -> fails and says why"

run "$hook" timeout post v1.2.3
[ "$rc" -ne 0 ] || fail "timeout: should have failed"
[ "$(wc -l < "$work/args")" -eq 1 ] || fail "timeout: tried again"
grep -q "Look in the channel" <<<"$log" || fail "timeout: unexpected error: $log"
echo "ok: Discord doesn't answer -> fails, no second try"

run "$hook" 200 check
[ "$rc" -eq 0 ] || fail "check: exited $rc: $log"
[ ! -e "$work/sent.json" ] || fail "check: posted something"
[ ! -e "$work/gh" ] || fail "check: read a release"
run "$hook" 404 check
[ "$rc" -ne 0 ] || fail "check, dead webhook: should have failed"
echo "ok: check -> says if the webhook works, posts nothing"

release false false '## 1.2.3

### Features

* the shop closes at night ([3bd01ce](https://example.test/c/3bd01ce)), closes [#5](https://example.test/5)'
run "$hook" 200 post v1.2.3
[ "$rc" -eq 0 ] || fail "closes: exited $rc: $log"
jq -e '.embeds[0].description | startswith("• the shop closes at night\n")' "$work/sent.json" > /dev/null ||
  fail "closes: $(jq .embeds[0].description "$work/sent.json")"
echo "ok: \"closes\" in a sentence -> kept, the issue link isn't"

echo "All Discord announcement checks passed."
