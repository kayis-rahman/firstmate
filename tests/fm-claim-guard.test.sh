#!/usr/bin/env bash
# Behavior tests for bin/fm-claim-guard.sh: the live proof read, the screenshot
# record and the Claude Stop block, against a fake forge.
set -u
# shellcheck source=tests/lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
command -v go >/dev/null 2>&1 || { printf '1..0 # SKIP go toolchain not installed\n'; exit 0; }
command -v jq >/dev/null 2>&1 || fail "jq is required"

TMP=$(fm_test_tmproot fm-claim-guard)
CODE="$TMP/code"
mkdir -p "$CODE/bin" "$CODE/go" "$CODE/state" "$CODE/config" "$TMP/fake"
cp "$ROOT/bin/fm-claim-guard.sh" "$ROOT/bin/fm-primary-scope-lib.sh" "$CODE/bin/"
cp -R "$ROOT/go/cmd" "$ROOT/go/internal" "$ROOT/go/go.mod" "$CODE/go/"
printf '# fixture\n' >"$CODE/AGENTS.md"
git -C "$CODE" init -q
GUARD="$CODE/bin/fm-claim-guard.sh"
unset FM_HOME FM_STATE_OVERRIDE FM_ROOT_OVERRIDE FM_TASK_ID FM_CLAIM_GUARD_MAX_AGE_MIN GROK_AGENT GROK_HOOK_EVENT

cat >"$TMP/fake/gh-axi" <<'SH'
#!/usr/bin/env bash
# Answers "api <path> ... --jq <expr>" with what that jq expression would print.
[ ! -e "$FAKE/down" ] || { echo "forge unreachable" >&2; exit 1; }
case "$2" in
  */files) cat "$FAKE/files" ;;
  */check-runs) printf 'build\tcompleted\tsuccess\nlint\tin_progress\t\n' ;;
  */status) ;;
  */pulls/*)
    state=$(cat "$FAKE/state") merged=false
    [ "$state" != merged ] || { state=closed merged=true; }
    printf '%s\t%s\tfalse\ttrue\tclean\t%s\t%s\n' "$state" "$merged" "$(cat "$FAKE/head")" "$(base64 <"$FAKE/body" | tr -d '\n')" ;;
esac
SH
printf '#!/usr/bin/env bash\necho "claude weekly 61%% left"\n' >"$TMP/fake/quota-axi"
# shellcheck disable=SC2016 # $1 belongs to the fake script
printf '#!/usr/bin/env bash\necho "state: working · detail for $1"\n' >"$CODE/bin/fm-crew-state.sh"
chmod +x "$TMP/fake/gh-axi" "$TMP/fake/quota-axi" "$CODE/bin/fm-crew-state.sh"
export FAKE="$TMP/fake" PATH="$TMP/fake:$PATH"

URL=https://github.com/acme/app/pull/7
HEAD1=1111111aaaaaaabbbbbbbccccccc2222222ddddd
HEAD2=3333333aaaaaaabbbbbbbccccccc2222222ddddd
echo open >"$FAKE/state"
echo "$HEAD1" >"$FAKE/head"
echo 'ui/menu.tscn' >"$FAKE/files"
: >"$FAKE/body"
printf 'kind=ship\npr=%s\n' "$URL" >"$CODE/state/task-a.meta"

"$GUARD" --help >/dev/null || fail "--help failed (build?)"

stop() { jq -n --arg m "$1" '{last_assistant_message:$m, stop_hook_active:false}' | "$GUARD" stop-hook; }
blocked() { # <message> <needle>
  local out
  out=$(stop "$1")
  [ "$(printf '%s' "$out" | jq -r '.decision // empty')" = block ] || fail "not blocked: $1 ($out)"
  case "$out" in *"$2"*) ;; *) fail "block for '$1' lacks '$2': $out" ;; esac
}
allowed() {
  local out
  out=$(stop "$1") || fail "stop hook failed on: $1"
  [ -z "$out" ] || fail "blocked: $1 ($out)"
}

allowed "All quiet."
blocked "The fix is ready for review: $URL" "proof $URL"
pass "a message naming a PR with no live read is blocked"

out=$("$GUARD" proof "$URL") || fail "proof failed: $out"
for needle in "mergeable: true (clean)" "head: $HEAD1" "checks: 1 passed, 0 failing, 1 pending; pending: lint" \
  "worker task-a: state: working" "claude weekly 61% left" "screenshots: NOT OK"; do
  assert_contains "$out" "$needle" "proof output lacks '$needle'"
done
pass "proof prints mergeability, head, checks, worker activity and reviewer quota"

allowed "Progress: the checks are still running on $URL"
blocked "Ready for you to merge: $URL" "no screenshots"
pass "a fresh read allows progress but not a merge offer without screenshots"

printf '![a](https://example.test/a.png)\n' >"$FAKE/body"
"$GUARD" reviewed "$URL" --head "$HEAD1" >/dev/null 2>&1 && fail "screenshots naming no head were accepted"
printf 'Screenshots: 1111111\n![a](https://example.test/a.png)\n' >"$FAKE/body"
"$GUARD" proof "$URL" >/dev/null
blocked "Merge $URL?" "not reviewed"
"$GUARD" reviewed "$URL" --head "$HEAD1" >/dev/null || fail "review not recorded"
"$GUARD" proof "$URL" >/dev/null
allowed "Merge $URL?"
pass "a merge offer needs reviewed screenshots naming the head"

printf 'Screenshots: 1111111\n![a](https://example.test/b.png)\n' >"$FAKE/body"
"$GUARD" proof "$URL" >/dev/null
OTHER=https://github.com/acme/app/pull/8
echo merged >"$FAKE/state"
"$GUARD" proof "$OTHER" >/dev/null
echo open >"$FAKE/state"
allowed "$URL is not ready to merge."
allowed "Nothing is being offered for merge: $URL"
allowed "Status: $URL
The other fix is ready to merge into local main."
allowed "Still open: $URL. I will merge the helper into local main next."
allowed "Still open: $URL
Ready to merge was $OTHER, now merged."
allowed "Still open: $URL. Ready for the merge record on PR #8."
allowed "$URL is not yet ready to merge."
allowed "I won't merge it: $URL"
allowed "PR: $URL. It closes #12; nothing is being offered for merge."
blocked "$URL has no conflicts and is ready to merge." "changed since"
blocked "$URL with no conflicts is ready to merge" "changed since"
blocked "PR: $URL. Why not merge it?" "changed since"
blocked "PR: $URL. It closes #12 and is ready to merge." "changed since"
blocked "PR: $URL. Merge it and close #12?" "changed since"
blocked "PR: $URL. Should I merge to main?" "changed since"
blocked "PR: $URL. Should I merge the change?" "changed since"
blocked "PR: $URL. It is ready to merge whenever you are." "changed since"
blocked "PR: $URL. Shall I merge these two?" "changed since"
blocked "Shall I merge #7?
$URL" "changed since"
blocked "PR: $URL. Checks passed. Shall I merge?" "changed since"
blocked "PR: $URL. Want me to merge it now?" "changed since"
blocked "PR: $URL. Ready for your review." "changed since"
blocked "PR: $URL

Shall I merge it?" "changed since"
pass "only a merge offer for that PR is blocked"
printf 'Screenshots: 1111111\n![a](https://example.test/a.png)\n' >"$FAKE/body"
"$GUARD" proof "$URL" >/dev/null

printf 'Screenshots: 1111111\n![a](https://example.test/b.png)\n' >"$FAKE/body"
"$GUARD" proof "$URL" >/dev/null
blocked "Merge $URL?" "changed since"
echo "$HEAD2" >"$FAKE/head"
"$GUARD" proof "$URL" >/dev/null
blocked "Merge $URL?" "names head 3333333aaaaa"
"$GUARD" reviewed "$URL" --head "$HEAD1" >/dev/null 2>&1 && fail "review of a superseded head was accepted"
pass "new screenshots or a new head need a new review"

"$GUARD" not-visual "$URL" --head "$HEAD2" "test-only change" >/dev/null || fail "not-visual not recorded"
allowed "Merge $URL?"
echo 'server/main.go' >"$FAKE/files"
echo "$HEAD1" >"$FAKE/head"
rm -f "$CODE/state/claim-guard/"*.review.json
"$GUARD" proof "$URL" >/dev/null
allowed "Merge $URL?"
pass "a change nobody sees needs no screenshots"

out=$(jq -n --arg m "Status: $URL" '{last_assistant_message:$m}' | FM_CLAIM_GUARD_MAX_AGE_MIN=1 "$GUARD" stop-hook)
[ -z "$out" ] || fail "a fresh receipt was refused"
receipt="$CODE/state/claim-guard/github.com_acme_app_pull_7.json"
jq '.time = 1' "$receipt" >"$receipt.new" && mv "$receipt.new" "$receipt"
blocked "Status: $URL" "no successful live read"
echo merged >"$FAKE/state"
"$GUARD" proof "$URL" >/dev/null
jq '.time = 1' "$receipt" >"$receipt.new" && mv "$receipt.new" "$receipt"
allowed "Merged: $URL"
pass "a receipt ages out unless the PR is merged or closed"

touch "$FAKE/down"
"$GUARD" proof "$URL" >/dev/null && fail "an unreadable PR exited 0"
blocked "Checks are green on $URL" "could not be checked"
allowed "I could not check $URL just now."
rm "$FAKE/down"
pass "an unreadable PR supports no claim"

FM_TASK_ID=w1 stop "Merge https://github.com/acme/app/pull/99" | grep . && fail "the hook acted in a task worker"
printf 'mate\n' >"$CODE/.fm-secondmate-home"
allowed "Merge https://github.com/acme/app/pull/99"
pass "the stop hook is silent outside the main primary"
