#!/usr/bin/env bash
# fm-survive-list.sh - deterministic "what must survive a compaction" list.
#
# Usage: fm-survive-list.sh
#   Prints a short, bounded block built ONLY from this home's durable records,
#   with no model call and no network: open PR URLs (the `pr=` line of each
#   state/*.meta), open captain decisions (the folded open set of each
#   state/*.status, bin/fm-classify-lib.sh), live tasks (state/*.meta), and a
#   pointer to the captain rules. bin/fm-session-start.sh prints it first in a
#   context re-emit whose source is `compact`, so the facts a compaction is
#   most likely to drop are the first thing the resumed session reads.
#   Each list is capped (FM_SURVIVE_MAX, default 8) and each line truncated, so
#   the block stays small; a capped list says how many more records exist.
#   Always exits 0: it is a reporting aid, never a gate.
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
FM_ROOT="${FM_ROOT_OVERRIDE:-$(cd "$SCRIPT_DIR/.." && pwd)}"
FM_HOME="${FM_HOME:-${FM_ROOT_OVERRIDE:-$FM_ROOT}}"
STATE="${FM_STATE_OVERRIDE:-$FM_HOME/state}"
MAX=${FM_SURVIVE_MAX:-8}
case "$MAX" in '' | *[!0-9]*) MAX=8 ;; esac

# shellcheck source=bin/fm-classify-lib.sh
. "$SCRIPT_DIR/fm-classify-lib.sh" 2>/dev/null || true # best effort: decisions are skipped without it

clip() { # <text>: one line, at most 150 characters
  local s=$1
  s=${s//$'\t'/ }
  [ "${#s}" -le 150 ] || s="${s:0:147}..."
  printf '%s' "$s"
}

meta_get() { # <file> <key>: first value of key=
  local line
  while IFS= read -r line || [ -n "$line" ]; do
    case "$line" in "$2="*) printf '%s' "${line#*=}"; return 0 ;; esac
  done < "$1"
  return 0
}

prs=() decisions=() tasks=()
for meta in "$STATE"/*.meta; do
  [ -f "$meta" ] && [ ! -L "$meta" ] || continue
  id=$(basename "$meta" .meta)
  kind=$(meta_get "$meta" kind)
  project=$(meta_get "$meta" project)
  tasks+=("$id (${kind:-?}${project:+, ${project##*/}})")
  pr=$(meta_get "$meta" pr)
  # A ready worker reports its PR in the status line before any pr= identity
  # is armed, so the newest PR URL there counts for a live task.
  if [ -z "$pr" ] && [ -f "$STATE/$id.status" ] && [ ! -L "$STATE/$id.status" ]; then
    pr=$(tail -n 50 "$STATE/$id.status" 2>/dev/null \
      | grep -Eo 'https?://[^[:space:])]+/(pull|pulls|merge_requests|-/merge_requests)/[0-9]+' | tail -n 1)
  fi
  [ -z "$pr" ] || prs+=("$id $pr")
done
if declare -F status_open_decisions >/dev/null 2>&1; then
  for status in "$STATE"/*.status; do
    [ -f "$status" ] && [ ! -L "$status" ] || continue
    id=$(basename "$status" .status)
    while IFS=$'\t' read -r key verb summary || [ -n "$key" ]; do
      [ -n "$key" ] || continue
      decisions+=("$id $verb [$key]: $summary")
    done < <(status_open_decisions "$status" 2>/dev/null)
  done
fi

print_list() { # <title> <items...>
  local title=$1 n i=0 item
  shift
  n=$#
  printf '%s (%s):\n' "$title" "$n"
  [ "$n" -gt 0 ] || { printf '  none\n'; return 0; }
  for item in "$@"; do
    [ "$i" -lt "$MAX" ] || break
    printf '  - %s\n' "$(clip "$item")"
    i=$((i + 1))
  done
  [ "$n" -le "$MAX" ] || printf '  ... %s more not shown (cap FM_SURVIVE_MAX=%s)\n' "$((n - MAX))" "$MAX"
}

printf 'SURVIVE LIST - built from durable records only, no model call; resume from this, not from memory\n'
print_list 'PRs of live tasks (state not rechecked)' ${prs[@]+"${prs[@]}"}
print_list 'Open decisions' ${decisions[@]+"${decisions[@]}"}
print_list 'Live tasks' ${tasks[@]+"${tasks[@]}"}
printf 'Captain rules: data/captain.md, data/captain-shared.md, data/learnings.md (read before work they govern)\n'
exit 0
