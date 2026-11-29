#!/usr/bin/env bash
# fm-browser-booking.sh - queue for exclusive use of a named browser profile,
# shared by every Firstmate home on this machine.
#
# Usage:
#   fm-browser-booking.sh request <profile> [--wait <seconds>] [--as <name>] [--pid <pid>]
#       Join the profile's queue and wait until the caller holds it. Exit 0 is
#       the grant, so a worker that must wait runs this as a background job and
#       is notified by its completion; no supervisor relays the handover.
#       Without --wait it waits as long as it takes. When --wait runs out it
#       exits 75 and the caller keeps its place; request again to resume
#       waiting (--wait 0 never waits). Repeating a request records the new
#       process and keeps the place while the old one lives; a caller whose old
#       process is already gone was reclaimed and rejoins at the back.
#   fm-browser-booking.sh release <profile> [--as <name>]
#       Give up the caller's booking or queue place; the next in line then
#       holds the profile. A caller with neither is a silent no-op.
#   fm-browser-booking.sh status [<profile>]
#       Show the holder and the queue, for one profile or for all of them.
#
# A profile is a directory under $FM_BROWSER_ROOT (default
# ~/.local/share/fm-browser-profiles), the fm-browser wrapper's profile root, so
# a mistyped name is refused instead of opening a second queue.
# The booking is cooperative: this script never opens, drives, or closes a
# browser.
#
# Caller identity is the home plus a name. The name is --as, else FM_TASK_ID,
# else the task named by FM_TASK_INBOX, else "firstmate". The home is the one
# holding FM_TASK_INBOX, else FM_HOME, else this checkout.
#
# A booking or queue place is reclaimed only when its recorded process is proven
# gone: the pid no longer exists, or now names a process with a different start
# time. Anything unreadable counts as still there. The recorded process is the
# calling agent (the harness in this command's ancestry), or --pid.
#
# State: one file per profile under $FM_BROWSER_BOOKING_ROOT (default
# ~/.local/state/firstmate/browser-bookings of the account's real home, even
# when HOME is overridden), one "pid<TAB>start<TAB>epoch<TAB>name<TAB>home" line
# per caller, first line holding. FM_BROWSER_BOOKING_POLL sets the wait's poll
# seconds (default 5).
#
# Exit codes: 0 ok or granted, 1 error, 2 usage, 75 still queued.
set -eu

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ACCOUNT_HOME="$(eval echo "~$(id -un)")"
PROFILE_ROOT="${FM_BROWSER_ROOT:-$ACCOUNT_HOME/.local/share/fm-browser-profiles}"
BOOKING_ROOT="${FM_BROWSER_BOOKING_ROOT:-$ACCOUNT_HOME/.local/state/firstmate/browser-bookings}"
CALLER_HOME="${FM_HOME:-$(cd "$SCRIPT_DIR/.." && pwd)}"
if [ -n "${FM_TASK_INBOX:-}" ]; then
  CALLER_HOME=${FM_TASK_INBOX%/state/*}
fi

usage() {
  echo "usage: fm-browser-booking.sh request <profile> [--wait <seconds>] [--as <name>] [--pid <pid>] | release <profile> [--as <name>] | status [<profile>]" >&2
  exit 2
}

die() {
  echo "error: $*" >&2
  exit 1
}

CMD=${1:-}
[ "$#" -eq 0 ] || shift
PROFILE=
case "$CMD" in
  request|release) [ "$#" -ge 1 ] || usage; PROFILE=$1; shift ;;
  status) [ "$#" -le 1 ] || usage; PROFILE=${1:-}; [ "$#" -eq 0 ] || shift ;;
  *) usage ;;
esac

WAIT=
NAME=
PID=
while [ "$#" -gt 0 ]; do
  [ "$#" -ge 2 ] || usage
  case "$CMD:$1" in
    request:--wait) WAIT=$2; case "$WAIT" in ''|*[!0-9]*) usage ;; esac ;;
    request:--pid) PID=$2; case "$PID" in ''|0|*[!0-9]*) usage ;; esac ;;
    request:--as|release:--as) NAME=$2 ;;
    *) usage ;;
  esac
  shift 2
done

require_profile() {
  case "$1" in ''|.*|*[!A-Za-z0-9._-]*) die "invalid profile name '$1'" ;; esac
  [ -d "$PROFILE_ROOT/$1" ] || die "unknown browser profile '$1' (no directory $PROFILE_ROOT/$1)"
}
[ -z "$PROFILE" ] && [ "$CMD" = status ] || require_profile "$PROFILE"

if [ -z "$NAME" ]; then
  NAME=${FM_TASK_ID:-}
  if [ -z "$NAME" ] && [ -n "${FM_TASK_INBOX:-}" ]; then
    NAME=${FM_TASK_INBOX##*/}
    NAME=${NAME%.inbox}
  fi
  NAME=${NAME:-firstmate}
fi
case "$NAME$CALLER_HOME" in *$'\t'*|*$'\n'*) die "the caller name and home must not contain tabs or newlines" ;; esac

# The lock helpers create STATE on source; point it at the shared booking root so
# this command never touches a home's own state.
mkdir -p "$BOOKING_ROOT"
FM_STATE_OVERRIDE=$BOOKING_ROOT
# shellcheck source=bin/fm-wake-lib.sh
. "$SCRIPT_DIR/fm-wake-lib.sh"

HELD_LOCK=
unlock() {
  [ -z "$HELD_LOCK" ] || fm_lock_release "$HELD_LOCK"
  HELD_LOCK=
}
trap unlock EXIT

lock() {  # <profile>
  fm_lock_acquire_wait "$BOOKING_ROOT/$1.lock" --refuse-unreapable || die "cannot lock the $1 booking queue under $BOOKING_ROOT"
  HELD_LOCK="$BOOKING_ROOT/$1.lock"
}

# proven_gone <pid> <start>: 0 only on positive evidence the process is gone.
proven_gone() {
  local now err
  if now=$(fm_pid_start_time "$1"); then
    [ "$now" != "$2" ]
    return
  fi
  err=$(LC_ALL=C kill -0 "$1" 2>&1) && return 1
  case "$err" in *"No such process"*) return 0 ;; esac
  return 1
}

# load_queue <profile>: set QUEUE to the profile's lines, minus proven-gone
# callers, persisting any reclaim. The caller holds the profile lock.
load_queue() {
  local file="$BOOKING_ROOT/$1.queue" pid start since name home dropped=0
  QUEUE=
  [ -e "$file" ] || return 0
  while IFS=$'\t' read -r pid start since name home; do
    if proven_gone "$pid" "$start"; then
      echo "reclaimed: $1 from $name ($home): process $pid is gone" >&2
      dropped=1
    else
      QUEUE+="$pid"$'\t'"$start"$'\t'"$since"$'\t'"$name"$'\t'"$home"$'\n'
    fi
  done < "$file"
  [ "$dropped" -eq 0 ] || save_queue "$1"
}

save_queue() {  # <profile>
  local tmp
  tmp=$(mktemp "$BOOKING_ROOT/.$1.tmp.XXXXXX")
  printf '%s' "$QUEUE" > "$tmp"
  mv -f -- "$tmp" "$BOOKING_ROOT/$1.queue"
}

# find_caller: set POSITION (1 = holder, 0 = absent) and HOLDER from QUEUE, and
# REST to every line but the caller's. With a replacement line, MERGED is QUEUE
# with the caller's line swapped for it in place.
find_caller() {  # [replacement-line]
  local pid start since name home n=0 line
  POSITION=0 HOLDER='' REST='' MERGED=''
  while IFS=$'\t' read -r pid start since name home; do
    [ -n "$pid" ] || continue
    n=$((n + 1))
    [ "$n" -ne 1 ] || HOLDER="$name ($home)"
    line="$pid"$'\t'"$start"$'\t'"$since"$'\t'"$name"$'\t'"$home"$'\n'
    if [ "$name" = "$NAME" ] && [ "$home" = "$CALLER_HOME" ]; then
      POSITION=$n
      MERGED+=${1:-}
    else
      REST+=$line
      MERGED+=$line
    fi
  done <<EOF
$QUEUE
EOF
}

show() {  # <profile>
  local pid start since name home n=0
  lock "$1"
  load_queue "$1"
  unlock
  if [ -z "$QUEUE" ]; then
    echo "$1: free"
    return
  fi
  while IFS=$'\t' read -r pid start since name home; do
    [ -n "$pid" ] || continue
    n=$((n + 1))
    if [ "$n" -eq 1 ]; then
      echo "$1: held by $name ($home) pid=$pid requested=$since"
    else
      echo "  $n. $name ($home) pid=$pid requested=$since"
    fi
  done <<EOF
$QUEUE
EOF
}

case "$CMD" in
  status)
    if [ -n "$PROFILE" ]; then
      show "$PROFILE"
    else
      for dir in "$PROFILE_ROOT"/*/; do
        [ -d "$dir" ] || continue
        dir=${dir%/}
        show "${dir##*/}"
      done
    fi
    ;;
  release)
    lock "$PROFILE"
    load_queue "$PROFILE"
    find_caller
    if [ "$POSITION" -gt 0 ]; then
      QUEUE=$REST
      save_queue "$PROFILE"
      echo "released: $PROFILE by $NAME"
    fi
    ;;
  request)
    if [ -z "$PID" ]; then
      # shellcheck source=bin/fm-session-lock-lib.sh
      . "$SCRIPT_DIR/fm-session-lock-lib.sh"
      PID=$(fm_harness_ancestry_pid) || die "no agent process found above this command; pass --pid <long-lived pid>"
    fi
    START=$(fm_pid_start_time "$PID") || die "cannot read the start time of process $PID"
    POLL=${FM_BROWSER_BOOKING_POLL:-5}
    deadline=
    [ -z "$WAIT" ] || deadline=$((SECONDS + WAIT))
    joined=0 reported=
    while :; do
      lock "$PROFILE"
      load_queue "$PROFILE"
      find_caller
      if [ "$joined" -eq 0 ]; then
        since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
        if [ "$POSITION" -gt 0 ]; then
          since=$(printf '%s' "$QUEUE" | awk -F '\t' -v n="$POSITION" 'NR == n { print $3 }')
        fi
        mine="$PID"$'\t'"$START"$'\t'"$since"$'\t'"$NAME"$'\t'"$CALLER_HOME"$'\n'
        if [ "$POSITION" -gt 0 ]; then
          find_caller "$mine"
          QUEUE=$MERGED
        else
          QUEUE+=$mine
        fi
        save_queue "$PROFILE"
        find_caller
        joined=1
      fi
      unlock
      case "$POSITION" in
        0) die "$NAME no longer has a place in the $PROFILE queue (released, or process $PID is gone)" ;;
        1) echo "granted: $PROFILE is held by $NAME; release it when finished"; exit 0 ;;
      esac
      if [ "$reported" != "$POSITION $HOLDER" ]; then
        reported="$POSITION $HOLDER"
        echo "queued: $PROFILE position $POSITION; held by $HOLDER"
      fi
      if [ -n "$deadline" ] && [ "$SECONDS" -ge "$deadline" ]; then
        exit 75
      fi
      sleep "$POLL"
    done
    ;;
esac
