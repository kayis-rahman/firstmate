#!/usr/bin/env bash
# Behavior tests for bin/fm-colab-gpu.sh against a fake colab CLI: no runtime,
# network, or compute units. The one thing that matters most is that no path
# leaves a runtime up.
# shellcheck disable=SC2015 # fail() exits, so "A && B || fail" is a plain assertion.
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

fail() { printf 'not ok - %s\n' "$1" >&2; [ -f "${LOG:-}" ] && cat "$LOG" >&2; exit 1; }
pass() { printf 'ok - %s\n' "$1"; }

if ! command -v go >/dev/null 2>&1; then
  printf 'ok - # SKIP go toolchain not installed\n'
  exit 0
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
mkdir -p "$TMP/code/bin/go-pilot" "$TMP/up"
cp "$ROOT/bin/fm-colab-gpu.sh" "$TMP/code/bin/"
( cd "$ROOT/go" && go build -o "$TMP/code/bin/go-pilot/colab-gpu" ./cmd/fm-colab-gpu ) || fail "go build failed"
TOOL="$TMP/code/bin/fm-colab-gpu.sh"
LOG="$TMP/out"

# The fake keeps one file per live runtime in $FAKE/up, holding its GPU.
cat > "$TMP/colab" <<'SH'
#!/usr/bin/env bash
cmd=$1; shift
name= gpu=
args=("$@")
while [ $# -gt 0 ]; do
  case $1 in -s) name=$2; shift ;; --gpu) gpu=$2; shift ;; esac
  shift
done
echo "$cmd ${args[*]}" >> "$FAKE/calls"
case $cmd in
  usage) printf 'Current balance: 100.00 compute units\nUsage rate: 2.00/hr\n' ;;
  sessions) for f in "$FAKE"/up/*; do [ -e "$f" ] && echo "[${f##*/}] ep | Hardware: $(cat "$f") | Shape: Standard"; done; true ;;
  new) case " ${FAKE_NO_GPU:-} " in *" $gpu "*) echo "HTTP 503"; exit 1 ;; esac; echo "$gpu" > "$FAKE/up/$name" ;;
  stop) [ -e "$FAKE/up/$name" ] || { echo "Session '$name' not found."; exit 1; }; rm "$FAKE/up/$name" ;;
  upload) ;;
  exec) [ -z "${FAKE_SLOW:-}" ] || sleep "$FAKE_SLOW"; [ -z "${FAKE_EXEC_FAILS:-}" ] || { echo "boom token=sekrit"; exit 1; } ;;
  download) printf 'result' > "${args[${#args[@]}-1]}" ;;
esac
SH
chmod +x "$TMP/colab"
export FAKE="$TMP" FM_COLAB_BIN="$TMP/colab" FM_COLAB_GPU_STATE="$TMP/state" FM_COLAB_GPU_IDLE=2s
# A 1x1 PNG.
printf 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==' | base64 -d > "$TMP/in.png"

up() { find "$TMP/up" -type f | wc -l | tr -d ' '; }
reset() { rm -rf "$TMP"/up/* "$TMP/state" "$TMP/calls"; }
mesh() { "$TOOL" mesh --input "$TMP/in.png" --out "$TMP/m.glb" "$@" > "$LOG" 2>&1; }
wait_down() { local _; for _ in $(seq 100); do [ "$(up)" = 0 ] && return 0; sleep 0.1; done; return 1; }

mesh || fail "mesh job failed"
[ "$(cat "$TMP/m.glb")" = result ] && [ "$(up)" = 1 ] || fail "success should write output and stay warm"
grep -q 'run cost about' "$LOG" && grep -q 'compute units before 100.00' "$LOG" || fail "units not reported"
pass "job writes its output, reports units, and stays warm"

mesh && fail "second job should refuse while a runtime is up"
grep -q 'already up' "$LOG" && [ "$(up)" = 1 ] || fail "refusal should leave the runtime alone"
mesh --reuse || fail "--reuse failed"
[ "$(grep -c '^new ' "$TMP/calls")" = 1 ] || fail "--reuse started a second runtime"
wait_down || fail "idle timer did not stop the runtime"
pass "refuses a second runtime, reuses on request, and stops when idle"

reset
FAKE_EXEC_FAILS=1 mesh && fail "failing job should exit non-zero"
[ "$(up)" = 0 ] || fail "failed job left a runtime up"
grep -q sekrit "$LOG" && fail "token was printed"
pass "a failed job stops its runtime and redacts tokens"

reset
FAKE_SLOW=3 "$TOOL" mesh --input "$TMP/in.png" --out "$TMP/m.glb" > "$LOG" 2>&1 &
job=$!
for _ in $(seq 100); do grep -q '^exec ' "$TMP/calls" 2>/dev/null && break; sleep 0.1; done
kill -TERM "$job"
wait "$job" && fail "interrupted job should exit non-zero"
[ "$(up)" = 0 ] || fail "interrupted job left a runtime up"
pass "an interrupted job stops its runtime"

reset
FAKE_SLOW=3 "$TOOL" mesh --input "$TMP/in.png" --out "$TMP/m.glb" > "$LOG" 2>&1 &
job=$!
for _ in $(seq 100); do grep -q '^exec ' "$TMP/calls" 2>/dev/null && break; sleep 0.1; done
kill -KILL "$job"
wait "$job" 2>/dev/null
wait_down || fail "killed job's runtime was not reaped"
pass "a killed job's runtime is stopped by the idle timer"

reset
FAKE_NO_GPU=L4 mesh && fail "mesh should fail when no L4 is free"
[ "$(up)" = 0 ] || fail "failed start left a runtime up"
[ "$(grep -c '^new ' "$TMP/calls")" = 1 ] || fail "must not fall back to another GPU by itself"
reset
mesh --gpu t4 && fail "mesh accepted a T4"
[ "$(up)" = 0 ] || fail "refused job started a runtime"
"$TOOL" texture --input "$TMP/in.png" --out "$TMP/t.glb" --stop > "$LOG" 2>&1 || fail "texture failed"
"$TOOL" video --input "$TMP/in.png" --prompt waves --out "$TMP/v.mp4" --stop > "$LOG" 2>&1 || fail "video failed"
[ "$(grep -c '^new .*--gpu L4' "$TMP/calls")" = 2 ] || fail "texture and video should default to L4"
mesh --gpu a100 --stop || fail "--gpu a100 failed"
grep -q 'new .*--gpu A100' "$TMP/calls" && [ "$(up)" = 0 ] || fail "no A100 on request, or --stop left it up"
pass "uses an L4 unless an A100 is asked for"

reset
mkdir -p "$TMP/state"
echo L4 > "$TMP/up/fmgpu-l4-1"
echo T4 > "$TMP/up/someone-else"
"$TOOL" sweep > "$LOG" 2>&1 || fail "sweep failed"
[ ! -e "$TMP/up/fmgpu-l4-1" ] && [ -e "$TMP/up/someone-else" ] || fail "sweep must stop only its own runtimes"
pass "sweep stops only this tool's runtimes"

reset
printf 'a\tcalm piano\t10\t1\n' > "$TMP/p.tsv"
printf 'a\tcalm piano\t0\t1\n' > "$TMP/bad.tsv"
"$TOOL" music --prompts "$TMP/bad.tsv" --out "$TMP/wav" > "$LOG" 2>&1 && fail "music accepted a clip shorter than 5 s"
[ ! -e "$TMP/calls" ] || fail "a bad prompts file must not start a runtime"
"$TOOL" music --prompts "$TMP/p.tsv" --out "$TMP/wav" --stop > "$LOG" 2>&1 && fail "the fake runtime returns no archive, so music should fail"
grep -q '^new .*--gpu T4' "$TMP/calls" && [ "$(up)" = 0 ] || fail "music should rent a T4 and leave nothing up"
pass "music rents a T4 and checks its prompts before renting"

reset
HOME="$TMP/nohome" HF_TOKEN='' "$TOOL" sfx --prompts "$TMP/p.tsv" --out "$TMP/wav" > "$LOG" 2>&1 && fail "sfx ran without a Hugging Face sign-in"
grep -q 'hf auth login' "$LOG" && [ ! -e "$TMP/calls" ] || fail "sfx must stop before renting when no sign-in exists"
pass "sfx stops before renting a runtime when Hugging Face is not signed in"

reset
"$TOOL" music --prompts "$TMP/p.tsv" --out "$TMP/wav" > "$LOG" 2>&1
[ "$(up)" = 1 ] && grep -q 'stops after' "$LOG" || fail "music without --stop should leave the runtime warm like video"
wait_down || fail "idle timer did not stop the music runtime"
pass "music uses the same idle timer as the other jobs and stops its runtime when idle"
