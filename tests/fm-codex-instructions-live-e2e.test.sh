#!/usr/bin/env bash
# tests/fm-codex-instructions-live-e2e.test.sh - live guard (live-harness-optin
# family) that the installed Codex receives the whole of AGENTS.md, both with
# the launch setting bin/fm-spawn.sh passes and, in a trusted checkout, from the
# tracked .codex/config.toml. `codex debug prompt-input` renders the prompt
# without a model call, so it runs by default wherever codex is installed.
set -u

# shellcheck source=tests/lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

fm_live_gate default-on FM_CODEX_INSTRUCTIONS_LIVE_E2E codex git jq

TMP=$(fm_test_tmproot fm-codex-instructions)
repo="$TMP/repo"
mkdir -p "$repo/.codex" "$TMP/codex-home"
repo=$(cd "$repo" && pwd -P)
cp "$ROOT/AGENTS.md" "$repo/AGENTS.md"
git -C "$repo" init -q
version=$(codex --version)

complete() {  # [codex args...]
  ( cd "$repo" && CODEX_HOME="$TMP/codex-home" codex debug prompt-input "$@" hello ) \
    | jq -e --rawfile doc "$repo/AGENTS.md" 'any(.[].content[]?.text; . != null and contains($doc | rtrimstr("\n")))' >/dev/null
}

complete -c project_doc_max_bytes=65536 \
  || fail "$version dropped part of AGENTS.md despite the launch setting"
pass "$version receives all of AGENTS.md with the launch setting"

cp "$ROOT/.codex/config.toml" "$repo/.codex/config.toml"
printf '[projects."%s"]\ntrust_level = "trusted"\n' "$repo" > "$TMP/codex-home/config.toml"
complete || fail "$version dropped part of AGENTS.md in a trusted checkout with the tracked .codex/config.toml"
pass "$version receives all of AGENTS.md from the tracked project configuration"
