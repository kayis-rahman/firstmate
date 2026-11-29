#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

HM="$tmp/home"
mkdir -p "$HM/state" "$HM/data/task1" "$HM/config"
printf 'state: done\n' > "$HM/state/task1.status"
printf 'big\n' > "$HM/data/task1/big.png"
dd if=/dev/zero of="$HM/data/task1/big.png" bs=1024 count=250 >/dev/null 2>&1
mkdir -p "$HM/data/task1/selectedfoo"
printf 'keep\n' > "$HM/data/task1/selectedfoo/x.png"
printf 'internal / 20\nexternal /Volumes/Nope 3\n' > "$HM/config/disk-thresholds"

FM_HOME="$HM" FM_ROOT_OVERRIDE="$ROOT" bash "$ROOT/bin/fm-hygiene.sh" report >/tmp/hygiene-report.txt
grep -q 'ALARM\|disk:' /tmp/hygiene-report.txt

# dry run does not delete
FM_HOME="$HM" FM_ROOT_OVERRIDE="$ROOT" bash "$ROOT/bin/fm-hygiene.sh" sweep >/tmp/hygiene-sweep.txt
test -f "$HM/data/task1/big.png"

# yes deletes large media only
FM_HOME="$HM" FM_ROOT_OVERRIDE="$ROOT" bash "$ROOT/bin/fm-hygiene.sh" sweep --yes >/tmp/hygiene-sweep2.txt
test ! -f "$HM/data/task1/big.png"
test -f "$HM/data/task1/selectedfoo/x.png"

# alarms and the watcher's early warning, against a fake df
# shellcheck source=bin/fm-timeout-lib.sh
. "$ROOT/bin/fm-timeout-lib.sh"
fail() { echo "FAIL: $*" >&2; exit 1; }
WH="$tmp/warn"
mkdir -p "$WH/state" "$WH/data" "$WH/config" "$tmp/fakebin"
cat > "$tmp/fakebin/df" <<SH
#!/usr/bin/env bash
echo "Filesystem 1024-blocks Used Available Capacity Mounted on"
echo "/dev/fake 999999999 1 \$((\$(cat "$tmp/free_gb") * 1048576)) 1% /"
SH
chmod +x "$tmp/fakebin/df"
free() { printf '%s\n' "$1" > "$tmp/free_gb"; }
alarms() { PATH="$tmp/fakebin:$PATH" FM_HOME="$WH" FM_ROOT_OVERRIDE="$ROOT" bash "$ROOT/bin/fm-hygiene.sh" alarms; }
printf 'internal / 15\nexternal /Volumes/Nope 3\n' > "$WH/config/disk-thresholds"
free 9
[ "$(alarms)" = "$(printf 'low\t/\t/ free 9.0GB, under 15GB')" ] || fail "alarms under the threshold: $(alarms)"
free 16
[ "$(alarms)" = "$(printf 'near\t/')" ] || fail "alarms inside the margin: $(alarms)"
free 17
[ -z "$(alarms)" ] || fail "alarms clear of the margin: $(alarms)"

# watch_once <free-gb>: one due disk check by the real watcher; prints how many
# disk warnings it has queued so far.
watch_once() {
  local status=0
  free "$1"
  rm -f "$WH/state/.disk-checked"
  PATH="$tmp/fakebin:$PATH" FM_HOME="$WH" FM_ROOT_OVERRIDE="$ROOT" FM_LIVE=0 \
    FM_POLL=1 FM_HEARTBEAT=999999 FM_CHECK_INTERVAL=999999 \
    fm_run_timed 8 "$ROOT/bin/fm-watch.sh" > "$tmp/watch.out" 2> "$tmp/watch.err" || status=$?
  { [ "$status" -eq 0 ] || [ "$status" -eq 124 ]; } || fail "watcher exit=$status: $(cat "$tmp/watch.err")"
  [ -e "$WH/state/.disk-checked" ] || [ ! -e "$WH/config/disk-thresholds" ] || fail "watcher never checked the disk"
  grep -c $'\tcheck\tdisk-low\t' "$WH/state/.wake-queue" 2>/dev/null || true
}
count() { local n; n=$(watch_once "$1"); printf '%s' "${n:-0}"; }
[ "$(count 50)" = 0 ] || fail "warned with room to spare"
[ "$(count 9)" = 1 ] || fail "no warning on crossing the threshold"
grep -q 'check: disk low: / free 9.0GB, under 15GB' "$tmp/watch.out" || fail "warning text: $(cat "$tmp/watch.out")"
[ "$(count 7)" = 1 ] || fail "warned twice while still low"
[ "$(count 16)" = 1 ] || fail "warned inside the margin"
[ "$(count 10)" = 1 ] || fail "warned again after swinging inside the margin"
[ "$(count 40)" = 1 ] || fail "warned on recovery"
[ "$(count 10)" = 2 ] || fail "no warning on a new crossing after recovery"
rm -f "$WH/config/disk-thresholds" "$WH/state/.disk-warned" "$WH/state/.wake-queue"
[ "$(count 1)" = 0 ] || fail "warned without config/disk-thresholds"
test ! -e "$WH/state/.disk-checked" || fail "checked the disk without config/disk-thresholds"
echo PASS
