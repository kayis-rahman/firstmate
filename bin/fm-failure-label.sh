#!/usr/bin/env bash
# fm-failure-label.sh - shadow-only "infrastructure or real defect" label for a
# failed check or pipeline step, logged beside bin/fm-env-cause.sh and beside
# what firstmate later decided.
#
# Usage: fm-failure-label.sh shadow  --job <id> [--text <failure text>]
#        fm-failure-label.sh decided --job <id> --decision <text>
#        fm-failure-label.sh report  [--job <id>]
#
# SHADOW ONLY. The label is a record for later comparison and nothing else: no
# command here retries, merges, dismisses, changes a wake, or alters any
# classification, and every subcommand exits 0 so a caller can never be made to
# fail or wait on it. It is off unless the presence flag
# config/failure-label-shadow exists.
#
# shadow   Reads the failure text (--text, or stdin when absent), asks the
#          Command Code plan model one fixed-choice question through
#          bin/fm-decision-api.sh --mode jev (so its quota guard, never-send
#          policy, and timeout apply; a refusal or outage logs nothing), runs
#          bin/fm-env-cause.sh classify on the same text, and appends one JSON
#          line to state/failure-label-shadow.log: the label, its confidence,
#          and whether env-cause named a cause. Only the job name and a
#          one-line, 300-character excerpt of the text are sent to the model.
# decided  Appends what firstmate decided for that job (for example retry,
#          real-defect-fix, dismissed-as-infra, waited), so the label can be
#          compared with the outcome later. It is typed by firstmate by hand;
#          nothing infers a decision.
# report   Prints the log, newest last, optionally for one job.
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
FM_ROOT="${FM_ROOT_OVERRIDE:-$(cd "$SCRIPT_DIR/.." && pwd)}"
FM_HOME="${FM_HOME:-${FM_ROOT_OVERRIDE:-$FM_ROOT}}"
CONFIG="${FM_CONFIG_OVERRIDE:-$FM_HOME/config}"
STATE="${FM_STATE_OVERRIDE:-$FM_HOME/state}"
LOG="$STATE/failure-label-shadow.log"
CHOICES='infrastructure-environment,real-defect'
QUESTION='A check or pipeline step failed. From this job name and failure line alone, is the failure caused by infrastructure or environment (network, runner, quota, flaky service, missing tool) or by a real defect in the code under test?'

CMD=${1:-}
[ "$#" -eq 0 ] || shift
JOB='' TEXT='' TEXT_SET=0 DECISION=''
while [ "$#" -gt 0 ]; do
  case "$1" in
    --job) JOB=${2-}; shift 2 || break ;;
    --text) TEXT=${2-}; TEXT_SET=1; shift 2 || break ;;
    --decision) DECISION=${2-}; shift 2 || break ;;
    *) shift ;;
  esac
done

command -v jq >/dev/null 2>&1 || exit 0
case "$JOB" in *[!A-Za-z0-9._-]*) exit 0 ;; esac

append() { # <json line>
  mkdir -p "$STATE" 2>/dev/null || return 0
  printf '%s\n' "$1" >> "$LOG" 2>/dev/null || true
}

case "$CMD" in
  shadow)
    [ -f "$CONFIG/failure-label-shadow" ] || exit 0
    [ -n "$JOB" ] || exit 0
    if [ "$TEXT_SET" -eq 0 ] && [ ! -t 0 ]; then TEXT=$(head -c 4000 2>/dev/null || true); fi
    [ -n "$TEXT" ] || exit 0
    excerpt=$(printf '%s' "$TEXT" | tr '\n\r\t' '   ' | cut -c1-300)
    env_cause=no
    [ -z "$(printf '%s\n' "$TEXT" | "$SCRIPT_DIR/fm-env-cause.sh" classify 2>/dev/null)" ] || env_cause=yes
    out=$("$SCRIPT_DIR/fm-decision-api.sh" --mode jev --job "$JOB" --status-line "$excerpt" \
      --question "$QUESTION" --choices "$CHOICES" --timeout 10 2>/dev/null) || exit 0
    label=$(printf '%s' "$out" | jq -r '.choice // empty' 2>/dev/null) || exit 0
    [ -n "$label" ] || exit 0
    conf=$(printf '%s' "$out" | jq -r '.confidence // 0' 2>/dev/null) || conf=0
    append "$(jq -cn --arg at "$(date +%s)" --arg job "$JOB" --arg label "$label" --arg conf "$conf" \
      --arg env "$env_cause" --arg ex "$excerpt" \
      '{event:"label",at:($at|tonumber),job:$job,label:$label,confidence:($conf|tonumber? // 0),env_cause:$env,excerpt:$ex}')"
    ;;
  decided)
    [ -n "$JOB" ] && [ -n "$DECISION" ] || exit 0
    append "$(jq -cn --arg at "$(date +%s)" --arg job "$JOB" --arg d "$DECISION" \
      '{event:"decided",at:($at|tonumber),job:$job,decision:$d}')"
    ;;
  report)
    [ -f "$LOG" ] || exit 0
    if [ -n "$JOB" ]; then jq -c --arg job "$JOB" 'select(.job == $job)' "$LOG" 2>/dev/null || true
    else cat "$LOG"; fi
    ;;
  *)
    printf 'usage: fm-failure-label.sh shadow|decided|report (see the script header)\n' >&2
    ;;
esac
exit 0
