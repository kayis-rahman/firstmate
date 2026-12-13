#!/usr/bin/env bash
# fm-reboot-recovery.sh - recover workers after a host restart.
# Usage: fm-reboot-recovery.sh detect | list | relaunch --note <text>
# One-line exec wrapper over go/cmd/fm-reboot-recovery (see its header for the
# behavior). FM_HOME selects the home; the code root is this checkout. The Go
# binary is built once on first use when absent.
set -u
D="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BIN="${FM_REBOOT_RECOVERY_BIN:-$D/go-pilot/reboot-recovery}"
if [ ! -x "$BIN" ] && command -v go >/dev/null 2>&1; then
  mkdir -p "$D/go-pilot" && (cd "$D/../go" && go build -o "$D/go-pilot/reboot-recovery" ./cmd/fm-reboot-recovery) >/dev/null 2>&1
fi
[ -x "$BIN" ] || exit 0
FM_ROOT="$D/.." FM_HOME="${FM_HOME:-$D/..}" exec "$BIN" "$@"
