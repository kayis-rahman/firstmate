#!/usr/bin/env bash
# Behavior tests for the Go fm-hygiene command (bin/go-pilot/hygiene) on a fake home, treehouse pool, runner,
# evidence store, and archive. xcrun is stubbed too, so no real simulator is read
# or changed, and ps is stubbed wherever the emergency step may signal. Nothing outside the temporary directory is read
# or removed: HOME is faked and treehouse, no-mistakes, and ps are stubs.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmp=$(mktemp -d)
tmp=$(cd "$tmp" && pwd -P)
trap 'chmod -R u+w "$tmp"; rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

ORIG_PATH=$PATH
GOCACHE=$(go env GOCACHE); GOPATH=$(go env GOPATH); export GOCACHE GOPATH
# The canonical build location (gitignored), so the watcher scenario below runs the real entry point.
GO_HYGIENE="$ROOT/bin/go-pilot/hygiene"
(cd "$ROOT/go" && go build -o "$GO_HYGIENE" ./cmd/fm-hygiene) || fail "go build of go/cmd/fm-hygiene failed"
export HOME="$tmp/user"
unset TREEHOUSE_ROOT FM_TREEHOUSE_ROOT_OVERRIDE NM_HOME TASKS_AXI_BACKEND FM_STATE_OVERRIDE FM_DATA_OVERRIDE FM_CONFIG_OVERRIDE

HM="$tmp/home"
AR="$tmp/archive"
SCR="$tmp/scratch"
TMPR="$tmp/tmproot"
DD="$HOME/Library/Developer/Xcode/DerivedData"
POOL="$HOME/.treehouse/demo-abc"
RUNNER="$tmp/actions-runner-a"
mkdir -p "$HM/state" "$HM/data" "$HM/config" "$tmp/stubs" "$POOL/1/demo" "$POOL/2/demo" "$POOL/3/demo" \
  "$RUNNER/_work/repo/.gocache" "$RUNNER/_work/repo/.gomodcache/m" "$RUNNER/bin" \
  "$HOME/.no-mistakes/evidence/OLDDONE" "$HOME/.no-mistakes/evidence/OLDLIVE" "$HOME/.no-mistakes/evidence/NEWDONE" \
  "$HM/data/finished/shots" "$HM/data/queued" "$HM/data/live" "$HM/data/refd" \
  "$HOME/.treehouse/fm-secondmate/abc/.treehouse/mate-pool/1/mate" "$HOME/.treehouse/stray/leftover" \
  "$AR/data-1/finished/simbuild" "$AR/data-1/queued/build" \
  "$SCR/dead/scratchpad" "$SCR/live/scratchpad" "$SCR/fresh/scratchpad" "$SCR/pinned/scratchpad"

cat > "$HOME/.treehouse/demo-abc/treehouse-state.json" <<JSON
{"worktrees":[{"name":"1","path":"$POOL/1/demo"},{"name":"2","path":"$POOL/2/demo"},{"name":"3","path":"$POOL/3/demo"}]}
JSON
cat > "$HOME/.treehouse/fm-secondmate/abc/.treehouse/mate-pool/treehouse-state.json" <<JSON
{"worktrees":[{"name":"1","path":"$HOME/.treehouse/fm-secondmate/abc/.treehouse/mate-pool/1/mate","leased":true,"lease_holder":"mate-task"}]}
JSON
cat > "$tmp/stubs/treehouse" <<'SH'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG"
case "$2" in */2/demo) tag=leased ;; *) tag=disposable ;; esac
if [ "${3:-}" = --yes ]; then rm -rf "$2"; exit 0; fi
[ "$tag" = disposable ] && echo "Dry run: would destroy 1 worktree in $2" || echo "Dry run: nothing disposable"
echo "  1     [$tag]  1 B  $2"
SH
cat > "$tmp/stubs/no-mistakes" <<'SH'
#!/usr/bin/env bash
status=completed
{ [ "$4" = OLDLIVE ] || [ "$4" = WTLIVE ]; } && status=running
printf 'run:\n  id: "%s"\n  status: %s\n' "$4" "$status"
SH
cat > "$tmp/stubs/ps" <<SH
#!/usr/bin/env bash
# The structured form (pid ppid etime cputime command) carries the processes the build-cache and helper routines read.
case "\$*" in *etime=*)
  [ ! -e "$tmp/xcodebuild" ] || echo "4242 1 00:10 0:01.00 /usr/bin/xcodebuild -project $HOME/proj/Real.xcodeproj -scheme X"
  [ ! -e "$tmp/xcodeloose" ] || echo "4243 1 00:10 0:01.00 /usr/bin/xcodebuild test -scheme X"
  [ ! -e "$tmp/leakedhelper" ] || echo "5151 1 2-00:00:00 0:01.00 npm exec @coding-solo/godot-mcp"
  [ ! -e "$tmp/livehelper" ] || { echo "5152 5153 2-00:00:00 0:01.00 npm exec @coding-solo/godot-mcp"; echo "5153 1 2-00:00:00 9:00.00 claude --resume"; }
  [ ! -e "$tmp/gradledaemon" ] || echo "5252 1 03:00:00 0:30.00 /java -cp /g.jar org.gradle.launcher.daemon.bootstrap.GradleDaemon 8.7"
  exit 0 ;; esac
[ ! -e "$tmp/worker" ] || echo "$RUNNER/bin/Runner.Worker"
[ ! -e "$tmp/scratchlive" ] || echo "bash $SCR/live/run.sh"
[ ! -e "$tmp/xcodebuild" ] || echo "/usr/bin/xcodebuild -project $HOME/proj/Real.xcodeproj -scheme X"
[ ! -e "$tmp/xcodeloose" ] || echo "/usr/bin/xcodebuild test -scheme X"
[ ! -e "$tmp/swiftbuild" ] || echo "/usr/bin/swift-build --package-path /x"
[ ! -e "$tmp/ddlive" ] || echo "swift-frontend -o $DD/Proj-abcdefghijklmnopqrstuvwxyzab/o"
[ ! -e "$tmp/pupalive" ] || echo "chrome --user-data-dir=$TMPR/puppeteer_dev_chrome_profile-live"
[ ! -e "$tmp/scratchlive" ] || echo "make -C $HOME/.no-mistakes/worktrees/repo1/WTBUSY"
SH
cat > "$tmp/stubs/xcrun" <<SH
#!/usr/bin/env bash
if [ "\$*" = "simctl list devices -j" ]; then
  state=Shutdown; [ ! -e "$tmp/booted" ] || state=Booted
  d() { printf '{"name":"%s","udid":"%s","state":"%s","dataPathSize":%s}' "\$1" "\$2" "\$3" "\$4"; }
  printf '{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-27-0":[%s,%s],"com.apple.CoreSimulator.SimRuntime.watchOS-27-0":[%s]}}' \\
    "\$(d 'iPhone 18 Pro' U-KEEP Shutdown 2048)" "\$(d 'iPad Air' U-EXTRA \$state 4096)" "\$(d 'Apple Watch' U-WATCH Shutdown 1)"
else
  echo "\$*" >> "$tmp/simctl.log"
fi
SH
# df: a fixed amount of free space, so the sweep's disk pressure never depends on this machine.
cat > "$tmp/stubs/df" <<SH
#!/usr/bin/env bash
for last; do :; done
[ -e "\$last" ] || exit 1
echo "Filesystem 1024-blocks Used Available Capacity Mounted on"
echo "/dev/fake 999999999 1 \$((\$(cat "$tmp/dfree") * 1048576)) 1% /"
SH
echo 500 > "$tmp/dfree"
# lsof lists files open on busy-vol only; like the real one it exits 1 with nothing to list.
cat > "$tmp/stubs/lsof" <<'SH'
#!/usr/bin/env bash
case "$*" in *busy-vol*) echo "COMMAND PID USER FD"; echo "bash 1 u cwd /x"; exit 0 ;; esac
exit 1
SH
# macOS stubs: mount, hdiutil, and uv, so no real mount, disk image, or uv cache is read or changed.
cat > "$tmp/stubs/mount" <<SH
#!/usr/bin/env bash
echo "/dev/disk1s1 on / (apfs, local)"
echo "/dev/disk9s1 on $TMPR/xc-mounted (apfs, local, nodev)"
for v in wool-a11y-vol busy-vol ext-vol stuck-vol; do echo "/dev/disk8s1 on $TMPR/\$v (apfs, local)"; done
echo "/dev/disk7s1 on $SCR/live/scratchpad/avdvol (apfs, local)"
SH
cat > "$tmp/stubs/hdiutil" <<SH
#!/usr/bin/env bash
if [ "\$1" = detach ]; then
  echo "detach \$2" >> "$tmp/hdiutil.log"
  case "\$2" in */stuck-vol) echo "hdiutil: couldn't unmount - Resource busy"; exit 16 ;; esac
  exit 0
fi
img() { printf '================================================\nimage-path      : %s\nimage-type      : sparse disk image\n/dev/disk8\tGUID_partition_scheme\t\n/dev/disk8s1\tApple_APFS\t%s\n' "\$1" "\$2"; }
echo "framework : 710"
img "$TMPR/wool-a11y.sparseimage" "$TMPR/wool-a11y-vol"
img "$TMPR/busy.sparseimage" "$TMPR/busy-vol"
img "$tmp/extimg/ext.sparseimage" "$TMPR/ext-vol"
img "$TMPR/stuck.sparseimage" "$TMPR/stuck-vol"
img "$tmp/extimg/avd.sparseimage" "$SCR/live/scratchpad/avdvol"
img "$tmp/extimg/other.dmg" "/Volumes/not-under-tmp"
SH
# Tool caches: stubs only, so no real npm, go, or brew cache is read or cleaned. go passes everything else through.
TC="$tmp/toolcache"; REAL_GO=$(command -v go)
mkdir -p "$TC/npm/_cacache" "$TC/go" "$TC/brew" "$TC/uv" "$HOME/Library/Caches/org.swift.swiftpm"
echo blob > "$HOME/Library/Caches/org.swift.swiftpm/blob"
cat > "$tmp/stubs/uv" <<SH
#!/usr/bin/env bash
case "\$*" in
  "cache dir") echo "$TC/uv" ;;
  "cache clean") echo "uv \$*" >> "$tmp/tools.log"; rm -rf "$TC/uv" ;;
esac
SH
for d in npm/_cacache go brew uv; do echo blob > "$TC/$d/blob"; done
cat > "$tmp/stubs/npm" <<SH
#!/usr/bin/env bash
case "\$*" in
  "config get cache") echo "$TC/npm" ;;
  "cache clean --force") echo "npm \$*" >> "$tmp/tools.log"; rm -rf "$TC/npm/_cacache" ;;
esac
SH
cat > "$tmp/stubs/go" <<SH
#!/usr/bin/env bash
case "\$*" in
  "env GOCACHE") echo "$TC/go" ;;
  "clean -cache") echo "go \$*" >> "$tmp/tools.log"; rm -rf "$TC/go" ;;
  *) exec "$REAL_GO" "\$@" ;;
esac
SH
cat > "$tmp/stubs/brew" <<SH
#!/usr/bin/env bash
case "\$*" in
  "--cache") echo "$TC/brew" ;;
  "cleanup --prune=all") echo "brew \$*" >> "$tmp/tools.log"; rm -rf "$TC/brew" ;;
esac
SH
chmod +x "$tmp/stubs/"*
export STUB_LOG="$tmp/treehouse.log" PATH="$tmp/stubs:$PATH"

echo "worktree=$POOL/3/demo" > "$HM/state/live.meta"
printf '## In flight\n- [ ] live - x\n## Queued\n- [ ] queued - x\n## Done\n- [x] finished - x\n- [x] refd - x\n' > "$HM/data/backlog.md"
echo img > "$HM/data/refd/ref.png"
echo "Use the reference sheet data/refd/ref.png for the pets." > "$HM/data/live/brief.md"
echo report > "$HM/data/finished/report.md"
echo shot > "$HM/data/finished/shots/a.png"
echo film > "$HM/data/finished/shots/a.mp4"
echo q > "$HM/data/queued/notes.txt"
echo l > "$HM/data/live/notes.txt"
echo c > "$RUNNER/_work/repo/.gocache/obj"
echo m > "$RUNNER/_work/repo/.gomodcache/m/go.mod"
chmod 555 "$RUNNER/_work/repo/.gomodcache/m"
for run in OLDDONE OLDLIVE NEWDONE; do echo log > "$HOME/.no-mistakes/evidence/$run/log"; done
touch -t 202601010000 "$HOME/.no-mistakes/evidence/OLD"*/log "$HOME/.no-mistakes/evidence/OLD"*
echo o > "$AR/data-1/finished/simbuild/o"
echo o > "$AR/data-1/queued/build/o"
printf 'runner-work-root %s\narchive-dir %s\nscratch-root %s\ntmp-root %s\n' "$RUNNER/_work" "$AR" "$SCR" "$TMPR" > "$HM/config/hygiene"
for n in dead live fresh pinned; do head -c 8192 /dev/zero > "$SCR/$n/scratchpad/big.bin"; done
touch -t 202001010000 "$SCR/dead/scratchpad/big.bin" "$SCR/dead/scratchpad" "$SCR/dead" "$SCR/live/scratchpad/big.bin" "$SCR/live/scratchpad" "$SCR/live" "$SCR/pinned/scratchpad/big.bin" "$SCR/pinned/scratchpad" "$SCR/pinned"
touch "$tmp/scratchlive" "$tmp/pupalive"
# macOS leftovers: Xcode DerivedData, build folders and browser profiles in the temp folder, disk images mounted there
mkdir -p "$HOME/proj/Real.xcodeproj" "$HOME/.no-mistakes/worktrees/repo1/WTDONE" "$HOME/.no-mistakes/worktrees/repo1/WTLIVE" "$tmp/extimg"
dd_folder() { # <name> [<workspace path of the project it was built for>]
  mkdir -p "$DD/$1/Build/Products"; head -c 4096 /dev/zero > "$DD/$1/Build/Products/o"
  [ -z "${2:-}" ] || printf '<?xml version="1.0"?>\n<plist><dict>\n\t<key>WorkspacePath</key>\n\t<string>%s</string>\n</dict></plist>\n' "$2" > "$DD/$1/info.plist"
}
S=abcdefghijklmnopqrstuvwxyzab
dd_folder "Proj-$S" "$HOME/proj/Real.xcodeproj"
dd_folder "Pinned-$S" "$HOME/proj/Other.xcodeproj"
dd_folder ModuleCache.noindex
dd_folder CompilationCache.noindex
printf 'x\n' > "$DD/info.txt"
# A folder is only leftover once nothing in it changed within the idle window.
find "$DD" -exec touch -t 202001010000 {} +
for n in wool-dd-final xc-fresh xc-mounted xc-pinned; do mkdir -p "$TMPR/$n/Build/Products"; head -c 4096 /dev/zero > "$TMPR/$n/Build/Products/o"; done
mkdir -p "$TMPR/gradle-out/.gradle" "$TMPR/gradle-live/build/outputs" "$TMPR/kayis-router-target/debug" "$TMPR/notes" "$TMPR/puppeteer_dev_chrome_profile-old" "$TMPR/puppeteer_dev_chrome_profile-live" "$TMPR/puppeteer_dev_chrome_profile-fresh"
printf 'Signature: 8a477f597d28d172789f06886806bc55\n' > "$TMPR/kayis-router-target/CACHEDIR.TAG"
head -c 8192 /dev/zero > "$TMPR/kayis-router-target/debug/o"
echo n > "$TMPR/notes/a.txt"; echo p > "$TMPR/puppeteer_dev_chrome_profile-old/Local State"; echo p > "$TMPR/puppeteer_dev_chrome_profile-live/Local State"; echo p > "$TMPR/puppeteer_dev_chrome_profile-fresh/Local State"
echo g > "$TMPR/gradle-out/.gradle/g"; echo g > "$TMPR/gradle-live/build/outputs/g"
for n in wool-dd-final xc-mounted xc-pinned gradle-out kayis-router-target notes puppeteer_dev_chrome_profile-old puppeteer_dev_chrome_profile-live; do find "$TMPR/$n" -exec touch -t 202001010000 {} +; done
mkdir -p "$TMPR/wool-a11y-vol" "$TMPR/busy-vol" "$TMPR/ext-vol" "$TMPR/stuck-vol" "$SCR/live/scratchpad/avdvol"
for img in "$TMPR/wool-a11y.sparseimage" "$TMPR/busy.sparseimage" "$TMPR/stuck.sparseimage" "$tmp/extimg/ext.sparseimage" "$tmp/extimg/avd.sparseimage"; do head -c 16384 /dev/zero > "$img"; touch -t 202001010000 "$img"; done
printf 'internal / 20\nexternal /Volumes/Nope 3\n' > "$HM/config/disk-thresholds"

hygiene() { FM_HOME="$HM" FM_ROOT_OVERRIDE="$ROOT" "$GO_HYGIENE" "$@"; }
has() { grep -qF -- "$2" "$1" || fail "missing '$2' in: $(cat "$1")"; }
snapshot() { find "$HOME" "$HM" "$AR" "$RUNNER" "$TMPR" "$tmp/extimg" | LC_ALL=C sort; }

# no-mistakes run copies: an ended, idle, unnamed one; a live, a busy, and a recent one
WTS="$HOME/.no-mistakes/worktrees/repo1"
mkdir -p "$WTS/WTGONE" "$WTS/WTBUSY" "$WTS/WTNEW"
for n in WTGONE WTBUSY WTNEW; do echo src > "$WTS/$n/f"; done
find "$WTS/WTGONE" "$WTS/WTBUSY" "$WTS/WTLIVE" -exec touch -t 202001010000 {} +

hygiene report > "$tmp/report"
has "$tmp/report" "CoreSimulator $HOME/Library/Developer/CoreSimulator size=0B budget=8GB"
has "$tmp/report" "would erase simulator iPhone 18 Pro (U-KEEP) size=2.0KB"
has "$tmp/report" "would delete simulator iPad Air (U-EXTRA) size=4.0KB"
has "$tmp/report" "would remove run copy $WTS/WTGONE size="
has "$tmp/report" "reserve: off (set reserve-gb in config/hygiene)"
has "$tmp/report" 'disk: /Volumes/Nope unavailable'
has "$tmp/report" "slot: 1 $POOL/1/demo status=available owner=this home class=idle/unleased (candidate)"
has "$tmp/report" "slot: 2 $POOL/2/demo status=leased owner=this home class=held-live (leased)"
has "$tmp/report" 'evidence: finished size='
# every pool is listed, including a secondmate's own root and a folder with no state; foreign ones are report-only
has "$tmp/report" 'pool: demo-abc owner=this home scope=swept slots=3'
has "$tmp/report" 'pool: fm-secondmate/abc/.treehouse/mate-pool owner=secondmate root abc scope=report-only slots=1'
has "$tmp/report" "pool: $HOME/.treehouse/stray owner=unknown scope=report-only"
has "$tmp/report" "status=report-only owner=secondmate root abc lease=mate-task"
# the macOS leftovers and the new tool caches are listed by report with their size, nothing acted on
has "$tmp/report" "DerivedData $DD size="
has "$tmp/report" "would remove derived data $DD/CompilationCache.noindex size="
has "$tmp/report" "would remove cargo folder $TMPR/kayis-router-target size="
has "$tmp/report" "would detach image $TMPR/wool-a11y-vol image=$TMPR/wool-a11y.sparseimage size="
has "$tmp/report" "would clean cache uv $TC/uv size="
has "$tmp/report" "would clean cache swiftpm $HOME/Library/Caches/org.swift.swiftpm size="

before=$(snapshot)
hygiene sweep > "$tmp/dry"
[ "$(snapshot)" = "$before" ] || fail "dry run changed files"
! grep -q -- --yes "$STUB_LOG" || fail "dry run called treehouse with --yes"
hygiene sweep > "$tmp/dry2"
[ "$(sed '/^disk:/d;/^ALARM:/d' "$tmp/dry")" = "$(sed '/^disk:/d;/^ALARM:/d' "$tmp/dry2")" ] || fail "plan is not deterministic"
has "$tmp/dry" "would remove slot demo-abc/1 $POOL/1/demo size="
has "$tmp/dry" "skip slot demo-abc/2 $POOL/2/demo: leased"
has "$tmp/dry" "skip slot demo-abc/3 $POOL/3/demo: held by live task"
has "$tmp/dry" "would remove cache $RUNNER/_work/repo/.gocache size="
has "$tmp/dry" "would remove run evidence $HOME/.no-mistakes/evidence/OLDDONE size="
has "$tmp/dry" "skip run evidence $HOME/.no-mistakes/evidence/OLDLIVE: run is running"
! grep -q NEWDONE "$tmp/dry" || fail "recent run evidence offered"
has "$tmp/dry" 'would archive evidence finished entries=2 videos=1 size='
has "$tmp/dry" 'skip evidence queued: task not done'
has "$tmp/dry" "skip slot fm-secondmate/abc/.treehouse/mate-pool/1 $HOME/.treehouse/fm-secondmate/abc/.treehouse/mate-pool/1/mate: owned by secondmate root abc (report only)"
has "$tmp/dry" 'skip evidence refd: referenced by the brief of live task live'
has "$tmp/dry" 'skip evidence live: task record still live'
has "$tmp/dry" "offer build output $AR/data-1/finished/simbuild size="
! grep -q 'queued/build' "$tmp/dry" || fail "build output of a queued task offered"
# worker scratch: only a dead, idle, unkept session is offered
has "$tmp/dry" "would remove scratch $SCR/dead size="
has "$tmp/dry" "skip scratch $SCR/live: live session (a process uses it)"
has "$tmp/dry" "skip scratch $SCR/fresh: changed within 120 min"
# Xcode DerivedData: everything in it goes, project folders, caches and files alike
for n in "Proj-$S" "Pinned-$S" ModuleCache.noindex CompilationCache.noindex info.txt; do has "$tmp/dry" "would remove derived data $DD/$n size="; done
# build folders and browser profiles in the temp folder: idle, unnamed by any process, not a mount point
has "$tmp/dry" "would remove xcode folder $TMPR/wool-dd-final size="
has "$tmp/dry" "would remove gradle folder $TMPR/gradle-out size="
has "$tmp/dry" "would remove cargo folder $TMPR/kayis-router-target size="
has "$tmp/dry" "would remove puppeteer profile folder $TMPR/puppeteer_dev_chrome_profile-old size="
has "$tmp/dry" "skip puppeteer profile folder $TMPR/puppeteer_dev_chrome_profile-live: live session (a process uses it)"
has "$tmp/dry" "skip puppeteer profile folder $TMPR/puppeteer_dev_chrome_profile-fresh: changed within 120 min"
has "$tmp/dry" "skip xcode folder $TMPR/xc-mounted: a volume is mounted on it"
has "$tmp/dry" "skip xcode folder $TMPR/xc-fresh: changed within 120 min"
! grep -q "$TMPR/notes" "$tmp/dry" || fail "a folder that is not build output was offered"
# mounted images: reported with the backing image and size; detached only when nothing holds the volume
has "$tmp/dry" "would detach image $TMPR/wool-a11y-vol image=$TMPR/wool-a11y.sparseimage size="
has "$tmp/dry" "(then remove the image)"
has "$tmp/dry" "would detach image $TMPR/ext-vol image=$tmp/extimg/ext.sparseimage size="
has "$tmp/dry" "(the image stays: outside the temp folders)"
has "$tmp/dry" "skip image $TMPR/busy-vol image=$TMPR/busy.sparseimage size="
has "$tmp/dry" ": files are open on it"
has "$tmp/dry" "skip image $SCR/live/scratchpad/avdvol image=$tmp/extimg/avd.sparseimage size="
has "$tmp/dry" ": live session (a process uses it)"
! grep -q 'not-under-tmp' "$tmp/dry" || fail "an image mounted outside the temp folders was listed"
[ ! -e "$tmp/hdiutil.log" ] || fail "dry run detached an image"
has "$tmp/dry" "would clean cache uv $TC/uv size="
has "$tmp/dry" "would clean cache swiftpm $HOME/Library/Caches/org.swift.swiftpm size="
# tool caches are listed with their size and cleaner, and nothing is cleaned in a dry run
has "$tmp/dry" "would clean cache npm $TC/npm/_cacache size="
has "$tmp/dry" "would clean cache go $TC/go size="
has "$tmp/dry" "would clean cache brew $TC/brew size="
[ ! -e "$tmp/tools.log" ] || fail "dry run ran a cache cleaner"
[ -d "$SCR/dead" ] || fail "dry run removed scratch"

# simulators: kept devices are erased, other iOS devices deleted, other platforms left; a dry run calls nothing
has "$tmp/dry" "would erase simulator iPhone 18 Pro (U-KEEP)"
has "$tmp/dry" "would delete simulator iPad Air (U-EXTRA)"
! grep -q U-WATCH "$tmp/dry" || fail "a non-iOS simulator was offered"
[ ! -e "$tmp/simctl.log" ] || fail "dry run changed a simulator"
touch "$tmp/booted"
hygiene sweep > "$tmp/booted.out"
has "$tmp/booted.out" "skip simulators: iPad Air is booted"
# a booted simulator is no reason to keep DerivedData: only a build or test run that uses a folder keeps it
has "$tmp/booted.out" "would remove derived data $DD/Proj-$S size="
! grep -q 'would delete simulator\|would erase simulator' "$tmp/booted.out" || fail "simulators offered while one is booted"
rm "$tmp/booted"
cp "$HM/config/hygiene" "$tmp/hygiene.conf"
printf 'simulator-keep iPad Air\n' >> "$HM/config/hygiene"
hygiene sweep > "$tmp/keeplist"
has "$tmp/keeplist" "would erase simulator iPad Air"
has "$tmp/keeplist" "would delete simulator iPhone 18 Pro"
cp "$tmp/hygiene.conf" "$HM/config/hygiene"
# run copies: only an ended, idle one no process names
has "$tmp/dry" "would remove run copy $WTS/WTGONE size="
has "$tmp/dry" "skip run copy $WTS/WTLIVE: run is running"
has "$tmp/dry" "skip run copy $WTS/WTBUSY: live session (a process uses it)"
has "$tmp/dry" "skip run copy $WTS/WTNEW: changed within 120 min"

touch "$tmp/worker"
hygiene sweep > "$tmp/busy"
has "$tmp/busy" "skip cache $RUNNER/_work/repo/.gocache: its runner has a job running"
rm "$tmp/worker"

# a running xcodebuild keeps only the DerivedData of its own project (and the shared caches); the other project's folder goes.
# A running swift build keeps the SwiftPM cache.
touch "$tmp/xcodebuild"
hygiene sweep > "$tmp/xcb"
has "$tmp/xcb" "skip derived data $DD/Proj-$S: a running xcodebuild is building $HOME/proj/Real.xcodeproj"
has "$tmp/xcb" "would remove derived data $DD/Pinned-$S size="
has "$tmp/xcb" "skip derived data $DD/ModuleCache.noindex: an Xcode build is running"
has "$tmp/xcb" "skip simulators: xcodebuild or a test runner is running"
has "$tmp/xcb" "skip cache swiftpm $HOME/Library/Caches/org.swift.swiftpm: a swift or xcode build is running"
! grep -q "would remove derived data $DD/Proj-$S" "$tmp/xcb" || fail "the folder of the project xcodebuild is building was offered"
rm "$tmp/xcodebuild"
# a build that names no project this sweep can find keeps every project folder
touch "$tmp/xcodeloose"
hygiene sweep > "$tmp/xcl"
has "$tmp/xcl" "skip derived data $DD/Proj-$S: a running xcodebuild names no project this sweep can find"
has "$tmp/xcl" "skip derived data $DD/Pinned-$S: a running xcodebuild names no project this sweep can find"
rm "$tmp/xcodeloose"
touch "$tmp/swiftbuild"
hygiene sweep > "$tmp/swb"
has "$tmp/swb" "skip cache swiftpm $HOME/Library/Caches/org.swift.swiftpm: a swift or xcode build is running"
has "$tmp/swb" "would remove derived data $DD/Proj-$S size="
rm "$tmp/swiftbuild"
touch "$tmp/ddlive"
hygiene sweep > "$tmp/ddl"
has "$tmp/ddl" "skip derived data $DD/Proj-$S: a process uses it"
has "$tmp/ddl" "would remove derived data $DD/Pinned-$S size="
rm "$tmp/ddlive"

# leaked helper processes and idle gradle daemons are listed by a dry run and never signalled by it; the plan names no pressure with room to spare
touch "$tmp/leakedhelper" "$tmp/livehelper" "$tmp/gradledaemon"
hygiene sweep > "$tmp/leak"
has "$tmp/leak" "-- leaked helper processes --"
has "$tmp/leak" "would stop leaked helper pid=5151 age=48h0m0s"
has "$tmp/leak" "skip helper pid=5152 age=48h0m0s: its parent session is alive (claude pid 5153)"
has "$tmp/leak" "-- android build leftovers --"
has "$tmp/leak" "skip gradle daemon pid=5252 version=8.7 age=3h0m0s: not idle for 30m0s yet"
has "$tmp/leak" "pressure: / free=500.0GB"
has "$tmp/leak" "level=ok"
! grep -q 'heavy slot' "$tmp/leak" || fail "queued for the heavy slot with room to spare"
rm "$tmp/leakedhelper" "$tmp/livehelper" "$tmp/gradledaemon"
# under the spawn floor the plan says it would go deep and queue for the heavy slot before the build-cache steps
echo 7 > "$tmp/dfree"
hygiene sweep > "$tmp/deep"
has "$tmp/deep" "level=deep"
has "$tmp/deep" "heavy slot: would queue for it (up to 10 min) before the build-cache steps"
echo 500 > "$tmp/dfree"

# keep list: nothing under or above a kept path goes
printf '%s\n%s\n%s\n%s\n%s\n' "$RUNNER/_work/repo/.gocache/obj" "$POOL/1" "$SCR/pinned" "$DD/Pinned-$S" "$TMPR/xc-pinned" > "$HM/config/hygiene-keep"
hygiene sweep --yes > "$tmp/kept"
has "$tmp/kept" "skip slot demo-abc/1 $POOL/1/demo: kept by keep list"
has "$tmp/kept" "skip cache $RUNNER/_work/repo/.gocache: kept by keep list"
[ -d "$POOL/1/demo" ] && [ -f "$RUNNER/_work/repo/.gocache/obj" ] || fail "kept path removed"
has "$tmp/kept" "skip scratch $SCR/pinned: kept by keep list"
has "$tmp/kept" "removed scratch $SCR/dead size="
has "$tmp/simctl.log" "simctl delete U-EXTRA"
has "$tmp/simctl.log" "simctl erase U-KEEP"
! grep -q U-WATCH "$tmp/simctl.log" || fail "a non-iOS simulator was changed"
[ ! -e "$WTS/WTGONE" ] || fail "ended run copy not removed"
[ -d "$WTS/WTLIVE" ] && [ -d "$WTS/WTBUSY" ] && [ -d "$WTS/WTNEW" ] || fail "live, busy, or recent run copy removed"
[ ! -e "$SCR/dead" ] || fail "dead scratch not removed"
[ -d "$SCR/live" ] && [ -d "$SCR/fresh" ] && [ -d "$SCR/pinned" ] || fail "live, recent, or kept scratch removed"
has "$tmp/kept" "cleaned cache npm $TC/npm/_cacache size="
for c in "npm cache clean --force" "go clean -cache" "brew cleanup --prune=all" "uv cache clean"; do has "$tmp/tools.log" "$c"; done
[ ! -e "$RUNNER/_work/repo/.gomodcache" ] || fail "read-only module cache not removed"
# macOS leftovers: the leftover ones go; kept, live, recent, mounted, held, and not-build-output ones stay
has "$tmp/kept" "skip derived data $DD/Pinned-$S: kept by keep list"
has "$tmp/kept" "skip xcode folder $TMPR/xc-pinned: kept by keep list"
for n in "Proj-$S" ModuleCache.noindex CompilationCache.noindex info.txt; do [ ! -e "$DD/$n" ] || fail "DerivedData $n not removed"; done
[ -d "$DD/Pinned-$S" ] && [ -d "$DD" ] || fail "kept DerivedData folder, or DerivedData itself, removed"
for n in wool-dd-final gradle-out kayis-router-target puppeteer_dev_chrome_profile-old; do [ ! -e "$TMPR/$n" ] || fail "leftover temp folder $n not removed"; done
for n in xc-fresh xc-mounted xc-pinned notes puppeteer_dev_chrome_profile-live puppeteer_dev_chrome_profile-fresh; do [ -d "$TMPR/$n" ] || fail "temp folder $n removed"; done
has "$tmp/hdiutil.log" "detach $TMPR/wool-a11y-vol"
has "$tmp/hdiutil.log" "detach $TMPR/ext-vol"
! grep -q 'busy-vol\|avdvol' "$tmp/hdiutil.log" || fail "a held or live volume was detached"
[ ! -e "$TMPR/wool-a11y.sparseimage" ] && [ ! -e "$TMPR/wool-a11y-vol" ] || fail "detached image under the temp folder not removed"
[ -f "$tmp/extimg/ext.sparseimage" ] && [ ! -e "$TMPR/ext-vol" ] || fail "image outside the temp folders removed"
has "$tmp/kept" "detach failed: hdiutil: couldn't unmount - Resource busy"
[ -f "$TMPR/stuck.sparseimage" ] && [ -d "$TMPR/stuck-vol" ] || fail "image removed though detach failed"
[ -f "$TMPR/busy.sparseimage" ] && [ -f "$tmp/extimg/avd.sparseimage" ] || fail "held or live image removed"
has "$tmp/kept" "cleaned cache swiftpm $HOME/Library/Caches/org.swift.swiftpm size="
[ ! -e "$HOME/Library/Caches/org.swift.swiftpm" ] || fail "SwiftPM cache not removed"
[ ! -e "$HOME/.no-mistakes/evidence/OLDDONE" ] || fail "old run evidence not removed"
[ -d "$HOME/.no-mistakes/evidence/OLDLIVE" ] || fail "active run evidence removed"
[ -f "$HM/data/finished/report.md" ] && [ ! -e "$HM/data/finished/shots" ] || fail "finished data not packed"
tar -tf "$AR/data/finished.tar" | grep -qx shots/a.png || fail "tar lacks the packed file"
! tar -tf "$AR/data/finished.tar" | grep -q 'mp4\|report.md' || fail "tar holds a video or report"
[ "$(cat "$AR/videos/data/finished/shots/a.mp4")" = film ] || fail "video not moved into the archive"
[ -f "$HM/data/queued/notes.txt" ] && [ -f "$HM/data/live/notes.txt" ] || fail "unfinished task data touched"
[ -f "$HM/data/refd/ref.png" ] || fail "a finished task folder named by a live brief was archived"
[ -d "$HOME/.treehouse/fm-secondmate/abc/.treehouse/mate-pool/1/mate" ] || fail "a secondmate pool slot was removed"
! grep -q 'fm-secondmate' "$STUB_LOG" || fail "treehouse was asked to destroy a foreign slot"
[ -f "$AR/data-1/finished/simbuild/o" ] || fail "build output removed without --archive-builds"

rm "$HM/config/hygiene-keep"
hygiene sweep --yes --archive-builds > "$tmp/all"
[ ! -e "$POOL/1/demo" ] && [ -d "$POOL/2/demo" ] && [ -d "$POOL/3/demo" ] || fail "slot removal"
! grep -q -- --include "$STUB_LOG" || fail "treehouse called with an --include flag"
[ ! -e "$AR/data-1/finished/simbuild" ] && [ -f "$AR/data-1/queued/build/o" ] || fail "build output removal"

# an unmounted archive keeps the originals
mkdir -p "$HM/data/finished/again"
echo x > "$HM/data/finished/again/x"
printf 'runner-work-root %s\narchive-dir /Volumes/fm-no-such-volume/a\nscratch-root %s\ntmp-root %s\n' "$RUNNER/_work" "$SCR" "$TMPR" > "$HM/config/hygiene"
hygiene sweep --yes > "$tmp/noarchive"
has "$tmp/noarchive" 'skip evidence finished: archive volume /Volumes/fm-no-such-volume is not mounted'
[ -f "$HM/data/finished/again/x" ] || fail "originals removed without an archive"

# an unreadable setting removes nothing
echo 'typo /x' >> "$HM/config/hygiene"
! hygiene sweep --yes >/dev/null 2>&1 || fail "swept with a bad config"
[ -f "$HM/data/finished/again/x" ] || fail "removed with a bad config"
rm "$tmp/stubs/ps" "$tmp/stubs/lsof"
PATH=${PATH#"$tmp/stubs:"}

# Slots classified by the real treehouse, not a stub: a clean idle pool copy is listed and removed.
# Capability-skipped when treehouse is not installed. npm, go, and brew stay stubbed, and the scratch root is empty.
if REAL_TH=$(PATH="$ORIG_PATH" command -v treehouse 2>/dev/null) && [ -n "$REAL_TH" ]; then
  rm -f "$tmp/stubs/treehouse"
  PATH="$tmp/stubs:$PATH"
  TH="$tmp/realth"; mkdir -p "$TH/noscratch"
  (
    cd "$TH" && git init -q --bare origin.git && git clone -q origin.git repo 2>/dev/null && cd repo &&
      git checkout -q -b main && git -c user.email=t@example.com -c user.name=t commit -q --allow-empty -m init &&
      git push -q origin main 2>/dev/null && TREEHOUSE_ROOT="$TH/pool" "$REAL_TH" init >/dev/null 2>&1 &&
      echo exit | TREEHOUSE_ROOT="$TH/pool" "$REAL_TH" get >/dev/null 2>&1
  ) || fail "could not prepare the real treehouse pool"
  printf 'archive-dir %s\nscratch-root %s\ntmp-root %s\n' "$AR" "$TH/noscratch" "$TH/noscratch" > "$HM/config/hygiene"
  slot=$(find "$TH/pool/.treehouse" -mindepth 2 -maxdepth 2 -type d | head -1)
  [ -d "$slot" ] || fail "real treehouse made no slot"
  hygiene sweep --treehouse-root "$TH/pool" > "$tmp/realdry"
  has "$tmp/realdry" "would remove slot "
  has "$tmp/realdry" "$slot"
  [ -d "$slot" ] || fail "dry run removed the real slot"
  hygiene sweep --yes --treehouse-root "$TH/pool" > "$tmp/realyes"
  has "$tmp/realyes" "removed slot "
  [ ! -d "$slot" ] || fail "real treehouse slot not removed"
  # An ignored video makes a slot treehouse calls disposable; the sweep archives the video, then removes the slot.
  (
    cd "$TH/repo" && printf '*.mp4\n' > .gitignore && git add .gitignore &&
      git -c user.email=t@example.com -c user.name=t commit -q -m ign && git push -q origin main 2>/dev/null &&
      echo 'echo film > clip.mp4' | TREEHOUSE_ROOT="$TH/pool" "$REAL_TH" get >/dev/null 2>&1
  ) || fail "could not prepare the video slot"
  slot=$(find "$TH/pool/.treehouse" -mindepth 3 -maxdepth 3 -type d | head -1)
  [ -f "$slot/clip.mp4" ] || fail "no ignored video in the slot"
  hygiene sweep --treehouse-root "$TH/pool" > "$tmp/vdry"
  has "$tmp/vdry" "would remove slot "
  has "$tmp/vdry" "1 video(s) move to the archive first"
  hygiene sweep --yes --treehouse-root "$TH/pool" > "$tmp/vyes"
  has "$tmp/vyes" "removed slot "
  [ ! -d "$slot" ] || fail "slot with an ignored video not removed"
  [ "$(find "$AR/videos/treehouse" -name clip.mp4 | head -1 | xargs cat)" = film ] || fail "ignored video not archived"
else
  echo "SKIP: treehouse is not installed; real slot classification not exercised"
fi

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
alarms() { PATH="$tmp/fakebin:$PATH" FM_HOME="$WH" FM_ROOT_OVERRIDE="$ROOT" "$GO_HYGIENE" alarms; }
printf 'internal / 15\nexternal /Volumes/Nope 3\n' > "$WH/config/disk-thresholds"
free 9
[ "$(alarms)" = "$(printf 'low\t/\t/ free 9.0GB, under 15GB')" ] || fail "alarms under the threshold: $(alarms)"
free 16
[ "$(alarms)" = "$(printf 'near\t/')" ] || fail "alarms inside the margin: $(alarms)"
free 17
[ -z "$(alarms)" ] || fail "alarms clear of the margin: $(alarms)"

# One ladder: with no internal line the alarm is the spawn floor plus the kept minimum, read from config/lane-capacity.
rm "$WH/config/disk-thresholds"
free 14
[ "$(alarms)" = "$(printf 'low\t/\t/ free 14.0GB, under 15GB')" ] || fail "default alarm is floor 10 + kept 5: $(alarms)"
printf '4\nmin-disk-gb 20 # floor\n' > "$WH/config/lane-capacity"
free 24
[ "$(alarms)" = "$(printf 'low\t/\t/ free 24.0GB, under 25GB')" ] || fail "alarm must follow the spawn floor: $(alarms)"
printf 'internal auto\n' > "$WH/config/disk-thresholds"
[ "$(alarms)" = "$(printf 'low\t/\t/ free 24.0GB, under 25GB')" ] || fail "internal auto must use the derived alarm: $(alarms)"
printf 'internal / 15\n' > "$WH/config/disk-thresholds"
[ -z "$(alarms)" ] || fail "an explicit internal line must win: $(alarms)"
printf '4\nmin-disk-gb 7.5\n' > "$WH/config/lane-capacity"
rm "$WH/config/disk-thresholds"
free 12
[ "$(alarms)" = "$(printf 'low\t/\t/ free 12.0GB, under 13GB')" ] || fail "a fractional floor rounds the alarm up: $(alarms)"
printf '4\nmin-disk-gb lots\n' > "$WH/config/lane-capacity"
free 14
[ "$(alarms)" = "$(printf 'low\t/\t/ free 14.0GB, under 15GB')" ] || fail "a malformed floor falls back to the default: $(alarms)"
rm "$WH/config/lane-capacity"
printf 'internal / 15\nexternal /Volumes/Nope 3\n' > "$WH/config/disk-thresholds"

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
  # A disk-critical wake ends the cycle before the early warning runs.
  [ -e "$WH/state/.disk-checked" ] || [ ! -e "$WH/config/disk-thresholds" ] || grep -q 'check: disk critical' "$tmp/watch.out" || fail "watcher never checked the disk"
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
# With no FM_ROOT_OVERRIDE the binary finds the code root and the disk-limit ladder from its own location.
printf '4\nmin-disk-gb 20\n' > "$WH/config/lane-capacity"
rm -f "$WH/config/disk-thresholds"
free 24
[ "$(PATH="$tmp/fakebin:$PATH" FM_HOME="$WH" "$GO_HYGIENE" alarms)" = "$(printf 'low\t/\t/ free 24.0GB, under 25GB')" ] || fail "no FM_ROOT_OVERRIDE: the binary must find its code root"
# A hygiene run under the threshold queues one disk-low wake through the existing wake queue, once.
printf 'internal / 15\n' > "$WH/config/disk-thresholds"
rm -f "$WH/state/.disk-warned" "$WH/state/.wake-queue"
free 30
PATH="$tmp/fakebin:$PATH" FM_HOME="$WH" FM_ROOT_OVERRIDE="$ROOT" "$GO_HYGIENE" report > "$tmp/r30" 2>&1 || true
[ ! -e "$WH/state/.wake-queue" ] || ! grep -q disk-low "$WH/state/.wake-queue" || fail "notified with room to spare"
free 9
PATH="$tmp/fakebin:$PATH" FM_HOME="$WH" FM_ROOT_OVERRIDE="$ROOT" "$GO_HYGIENE" report > "$tmp/r9" 2>&1 || true
grep -q 'disk alarm: notified firstmate' "$tmp/r9" || fail "report did not notify: $(cat "$tmp/r9")"
[ "$(grep -c $'\tcheck\tdisk-low\t' "$WH/state/.wake-queue")" = 1 ] || fail "no disk-low wake queued"
grep -q 'check: disk low: / free 9.0GB, under 15GB - hold new heavy work' "$WH/state/.wake-queue" || fail "wake text: $(cat "$WH/state/.wake-queue")"
PATH="$tmp/fakebin:$PATH" FM_HOME="$WH" FM_ROOT_OVERRIDE="$ROOT" "$GO_HYGIENE" report > "$tmp/r9b" 2>&1 || true
[ "$(grep -c $'\tcheck\tdisk-low\t' "$WH/state/.wake-queue")" = 1 ] || fail "second run queued a duplicate wake"

# Emergency step, against the same fake df. From here on ps is always the stub
# below, so the only processes that can be signalled are the dummies it lists.
rm -f "$WH/state/.disk-warned" "$WH/state/.wake-queue" "$WH/config/lane-capacity"
sleep 120 & build=$!
sleep 120 & child=$!
sleep 120 & other=$!
trap 'kill -KILL $build $child $other 2>/dev/null; wait 2>/dev/null; chmod -R u+w "$tmp"; rm -rf "$tmp"' EXIT
cat > "$tmp/fakebin/ps" <<SH
#!/usr/bin/env bash
case "\$*" in
  *lstart=,comm=*)
    echo "$build 1 S Mon Dec  7 10:00:00 2026 /Applications/Xcode.app/Contents/Developer/usr/bin/xcodebuild"
    echo "$child $build S Mon Dec  7 10:00:01 2026 /x/SWBBuildService"
    echo "$other 1 S Mon Dec  7 10:00:02 2026 /bin/zsh"
    ;;
  *) exec /bin/ps "\$@" ;;
esac
SH
chmod +x "$tmp/fakebin/ps"
state_of() { /bin/ps -o stat= -p "$1" | cut -c1; }
stopped() { [ "$(state_of "$1")" = T ]; }
estep() { PATH="$tmp/fakebin:$tmp/stubs:$PATH" FM_HOME="$WH" FM_ROOT_OVERRIDE="$ROOT" "$GO_HYGIENE" "$@"; }
printf 'reserve-gb 0.001\nemergency-pause yes\nscratch-root %s\ntmp-root %s\narchive-dir %s\n' "$tmp/none" "$tmp/none" "$AR" > "$WH/config/hygiene"

# the reserve is created only comfortably above the alarm, and only by --yes
RES="$WH/state/disk-reserve"
free 16
estep sweep --yes > "$tmp/res"
has "$tmp/res" "skip reserve $RES: free 16.0GB, recreated at 17.0GB or more"
[ ! -e "$RES" ] || fail "reserve created near the alarm"
free 40
estep sweep > "$tmp/res"
has "$tmp/res" "would create reserve $RES size=1.0MB"
[ ! -e "$RES" ] || fail "dry run created the reserve"
estep sweep --yes > "$tmp/res"
has "$tmp/res" "created reserve $RES size=1.0MB"
[ "$(wc -c < "$RES" | tr -d ' ')" = 1073741 ] || fail "reserve size: $(wc -c < "$RES")"

free 2
out=$(estep emergency)
case "$out" in critical*"under the 3GB emergency level; would free the reserve $RES; would pause 2 test processes") ;; *) fail "emergency dry run: $out" ;; esac
{ [ -e "$RES" ] && ! stopped "$build"; } || fail "emergency dry run acted"

critical() { grep -c $'\tcheck\tdisk-critical\t' "$WH/state/.wake-queue" 2>/dev/null || true; }
watch_once 2 >/dev/null
[ "$(critical)" = 1 ] || fail "no disk-critical wake: $(cat "$tmp/watch.out")"
grep -q 'check: disk critical: / free 2.0GB, under the 3GB emergency level; freed the 1.0MB reserve; paused 2 test processes' "$WH/state/.wake-queue" || fail "wake text: $(cat "$WH/state/.wake-queue")"
[ ! -e "$RES" ] || fail "reserve not freed"
{ stopped "$build" && stopped "$child"; } || fail "test processes not paused"
! stopped "$other" || fail "an unrelated process was paused"
watch_once 4 >/dev/null
[ "$(critical)" = 1 ] || fail "disk-critical woke twice in one episode"
stopped "$build" || fail "resumed under the kept minimum"
# the resume still happens after the watcher opt-in is removed
mv "$WH/config/disk-thresholds" "$tmp/thresholds"
free 5
rm -f "$WH/state/.disk-checked"
PATH="$tmp/fakebin:$PATH" FM_HOME="$WH" FM_ROOT_OVERRIDE="$ROOT" FM_LIVE=0 FM_POLL=1 FM_HEARTBEAT=999999 FM_CHECK_INTERVAL=999999 \
  fm_run_timed 8 "$ROOT/bin/fm-watch.sh" > "$tmp/watch.out" 2> "$tmp/watch.err" || true
{ ! stopped "$build" && ! stopped "$child"; } || fail "not resumed at the kept minimum"
[ ! -e "$WH/state/.disk-paused" ] && [ ! -e "$WH/state/.disk-critical" ] || fail "emergency markers left behind"
mv "$tmp/thresholds" "$WH/config/disk-thresholds"
# without emergency-pause a new episode wakes again and pauses nothing
printf 'reserve-gb 0\n' > "$WH/config/hygiene"
watch_once 2 >/dev/null
[ "$(critical)" = 2 ] || fail "no wake on a new episode"
grep -q 'nothing paused (emergency-pause is off)' "$WH/state/.wake-queue" || fail "pause-off wake text"
! stopped "$build" || fail "paused without opting in"
echo PASS
