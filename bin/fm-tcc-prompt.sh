#!/usr/bin/env bash
# fm-tcc-prompt.sh - report a macOS privacy (TCC) prompt left unanswered.
# Usage: fm-tcc-prompt.sh check --state DIR [--min-age SECONDS] [--ps-file FILE]
# One-line exec wrapper over go/cmd/fm-tcc-prompt (see its header for the
# behavior). The watcher polls it on its own short cadence (FM_TCC_PROMPT_SECS)
# because an unanswered prompt with the display off can wedge the GUI session
# within minutes. The Go binary is built once on first use when absent.
set -u
D="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BIN="${FM_TCC_PROMPT_BIN:-$D/go-pilot/tcc-prompt}"
if [ ! -x "$BIN" ] && command -v go >/dev/null 2>&1; then
  mkdir -p "$D/go-pilot" && (cd "$D/../go" && go build -o "$D/go-pilot/tcc-prompt" ./cmd/fm-tcc-prompt) >/dev/null 2>&1
fi
[ -x "$BIN" ] || exit 0
exec "$BIN" "$@"
