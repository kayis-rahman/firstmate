#!/usr/bin/env bash
# fm-stow-pairs.sh - proposal-only duplicate / out-of-date pair check for the
# firstmate notes the stow skill curates.
#
# Usage: fm-stow-pairs.sh [--max <pairs>] [--min-overlap <0..1>] [--dry-run]
#   Reads the bullet entries of $FM_HOME/data/learnings.md and
#   $FM_HOME/data/captain.md, picks the most word-similar entry pairs (at most
#   --max, default 12; overlap at least --min-overlap, default 0.35), and asks
#   the Command Code plan model one fixed-choice question per pair through
#   bin/fm-decision-api.sh --mode jev (its quota guard, never-send policy, and
#   timeout apply): same, newer-version, or unrelated. It PRINTS proposals and
#   nothing else: it never edits, moves, or deletes any file, and always exits 0.
#   A pair that involves a data/captain.md entry is shown as a "captain rule"
#   note and never proposed for removal; only learnings-only pairs get a
#   merge or drop proposal. --dry-run lists the candidate pairs without asking
#   the model. Each question sends the two entries cut to 200 characters; run
#   it only when the captain's stow pass wants it.
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
FM_ROOT="${FM_ROOT_OVERRIDE:-$(cd "$SCRIPT_DIR/.." && pwd)}"
FM_HOME="${FM_HOME:-${FM_ROOT_OVERRIDE:-$FM_ROOT}}"
DATA="${FM_DATA_OVERRIDE:-$FM_HOME/data}"
MAX=12 MIN=0.35 DRY=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --max) MAX=${2:-12}; shift 2 || break ;;
    --min-overlap) MIN=${2:-0.35}; shift 2 || break ;;
    --dry-run) DRY=1; shift ;;
    *) shift ;;
  esac
done
case "$MAX" in '' | *[!0-9]*) MAX=12 ;; esac
command -v jq >/dev/null 2>&1 || { printf 'fm-stow-pairs: jq missing; no proposals\n'; exit 0; }

QUESTION='Two notes from an operator knowledge file follow, A then B. Do they state the same thing, is B a newer version of A (or the reverse), or are they unrelated?'
CHOICES='same,newer-version,unrelated'

# Candidate pairs: "<score>\t<label A>\t<label B>\t<text A>\t<text B>", best first.
pairs=$(awk -v min="$MIN" '
  function norm(s,   t) { gsub(/<!--[^>]*-->/, "", s); t = tolower(s); gsub(/[^a-z0-9]+/, " ", t); return t }
  FNR == 1 { fidx++; fname = (FILENAME ~ /captain\.md$/) ? "captain.md" : "learnings.md" }
  /^- / {
    n++; txt[n] = $0; lab[n] = fname ":" FNR
    m = split(norm($0), w, " ")
    for (i = 1; i <= m; i++) if (length(w[i]) > 3) { if (!((n, w[i]) in tok)) { tok[n, w[i]] = 1; cnt[n]++ } ; words[n] = words[n] " " w[i] }
  }
  END {
    for (a = 1; a <= n; a++) {
      split(words[a], wa, " ")
      for (b = a + 1; b <= n; b++) {
        inter = 0
        for (k in wa) if ((b, wa[k]) in tok && !(seen[a, b, wa[k]]++)) inter++
        un = cnt[a] + cnt[b] - inter
        if (un > 0 && inter / un >= min) printf "%.3f\t%s\t%s\t%s\t%s\n", inter / un, lab[a], lab[b], txt[a], txt[b]
      }
    }
  }' "$DATA/learnings.md" "$DATA/captain.md" 2>/dev/null | sort -rn | head -n "$MAX")

if [ -z "$pairs" ]; then
  printf 'STOW PAIR CHECK: no similar entry pairs found; nothing to propose.\n'
  exit 0
fi
printf 'STOW PAIR CHECK (proposals only; nothing is edited)\n'
asked=0 proposed=0 total=0
while IFS=$'\t' read -r score la lb ta tb || [ -n "$score" ]; do
  [ -n "$score" ] || continue
  total=$((total + 1))
  if [ "$DRY" -eq 1 ]; then
    printf 'candidate %s: %s ~ %s\n' "$score" "$la" "$lb"
    continue
  fi
  line="A: ${ta:0:200} || B: ${tb:0:200}"
  out=$("$SCRIPT_DIR/fm-decision-api.sh" --mode jev --job stow-pair --status-line "$line" \
    --question "$QUESTION" --choices "$CHOICES" --timeout 10 2>/dev/null) || continue
  asked=$((asked + 1))
  label=$(printf '%s' "$out" | jq -r '.choice // empty' 2>/dev/null)
  conf=$(printf '%s' "$out" | jq -r '.confidence // 0' 2>/dev/null)
  case "$label" in same | newer-version) ;; *) continue ;; esac
  proposed=$((proposed + 1))
  case "$la$lb" in
    *captain.md*)
      printf 'SHOWN (captain rule, never proposed for removal): %s ~ %s model says %s (%s)\n' "$la" "$lb" "$label" "$conf" ;;
    *)
      printf 'PROPOSE: %s ~ %s model says %s (%s); review both and merge or drop the older by hand\n' "$la" "$lb" "$label" "$conf" ;;
  esac
done <<EOF
$pairs
EOF
[ "$DRY" -eq 1 ] || printf 'asked the model about %s of %s candidate pair(s); %s flagged (an unasked pair means the model was unavailable).\n' "$asked" "$total" "$proposed"
exit 0
