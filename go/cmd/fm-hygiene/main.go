// Command fm-hygiene is proactive disk and finished-work hygiene for a firstmate
// home. bin/fm-go-pilot-build.sh builds it to bin/go-pilot/hygiene, which every
// caller runs directly; the logic is in go/internal/hygiene.
//
// Usage:
//
//	fm-hygiene report [--treehouse-root PATH]
//	fm-hygiene sweep  [--yes] [--archive-builds] [--prune-remote-branches] [--treehouse-root PATH]
//	fm-hygiene alarms
//	fm-hygiene emergency [--yes]
//
// emergency: bin/fm-watch.sh's step for a nearly full internal volume (df of /,
//
//	cheap; dry run without --yes). It prints one line, "critical", "hold",
//	"clear", or "unknown", a tab, and what happened. Under the emergency level
//	it first deletes the reserve file, then, only with "emergency-pause yes",
//	stops (SIGSTOP) xcodebuild, xctest, and simulator test runner processes
//	with their descendants, recording them in state/.disk-paused. At the kept
//	minimum or above it continues (SIGCONT) them. Nothing is killed, and no
//	file but the reserve is removed.
//
// alarms: read-only and cheap (df only), for bin/fm-watch.sh's early warning.
//
//	One tab-separated line per configured mount that is short of room:
//	  low<TAB>mount<TAB>message   free space is under its threshold
//	  near<TAB>mount              at or over it, by less than 2 GB
//	A clear or unavailable mount prints nothing.
//
// report and sweep: when a mount is under its threshold they queue one "check:
// disk low" wake (bin/fm-wake-lib.sh), sharing state/.disk-warned with the
// watcher so a mount is announced once until it clears. They stop nothing.
//
// report: read-only inventory of free space, treehouse slot classification,
//
//	data folder size per task, and disk alarms when under threshold.
//
// sweep:  dry run by default; --yes executes. Every item prints what would be or
//
//	was done with its size, then the total and free space per mount.
//
// What sweep removes, in order:
//
//	treehouse slots   every pool under the treehouse root (default
//	                  $HOME/.treehouse). A slot goes only when no state/*.meta
//	                  names it, "treehouse destroy <path>" (dry run) calls it
//	                  disposable (idle, unleased, clean, merged), and it holds no
//	                  untracked video. Removal is "treehouse destroy <path>
//	                  --yes" with no --include-* flag, so treehouse decides.
//	                  An untracked video moves to <archive>/videos/treehouse
//	                  first (no archive: the slot stays). Pools a secondmate keeps
//	                  in its own root (<root>/<id>/.treehouse/<pool>) and slots
//	                  whose clone lives in a registered secondmate's home are
//	                  listed by report and never swept.
//	scratch           worker session folders under /private/tmp/claude-<uid>/s
//	                  (scratch-root overrides) whose session is no longer live:
//	                  no process names the folder in its command line or working
//	                  directory and nothing in it changed within
//	                  scratch-idle-minutes (default 120). Videos move to the
//	                  archive like any other removal.
//	tool caches       the npm cache, the Go build cache, the Homebrew download
//	                  cache, and the uv cache, each cleaned with the tool's own
//	                  command (npm cache clean --force, go clean -cache, brew
//	                  cleanup --prune=all, uv cache clean) and listed with its
//	                  size first; report lists them too. The SwiftPM cache
//	                  (~/Library/Caches/org.swift.swiftpm) has no usable clean
//	                  command, so its folder is removed, never while a swift or
//	                  xcodebuild process runs.
//	runner caches     .gocache and .gomodcache folders under the runner work
//	                  roots, never while that runner has a Runner.Worker.
//	run evidence      no-mistakes evidence folders untouched for longer than the
//	                  age limit, only for runs no-mistakes itself reports as
//	                  completed, failed, or cancelled.
//	task data         for a task that is done or gone from the markdown backlog
//	                  and has no state/<id>.meta, and whose folder no live
//	                  task's data/<live>/brief.md or launch brief names: everything except top-level
//	                  .md files is packed into <archive>/data/<id>.tar, read
//	                  back and verified, then the originals are removed.
//	build output      build, simbuild*, and DerivedData* folders inside the
//	                  archive's finished-task folders. Listed as an offer;
//	                  removed only with --archive-builds --yes.
//
//	runner leftovers  _temp, _tool, and _actions folders of an idle runner
//	                  (never while its Runner.Worker is live), and _diag logs
//	                  older than runner-diag-max-age-days (7).
//	no-mistakes       run logs older than no-mistakes-logs-max-age-days (7) for
//	                  runs no-mistakes reports as ended, and eval cases and
//	                  pools older than no-mistakes-eval-max-age-days (14) that
//	                  no process names. Run evidence keeps evidence-max-age-days.
//	project branches  in each clone under project-root (default
//	                  <home>/projects): local branches merged into the default
//	                  branch, or whose upstream is gone and whose PR is merged
//	                  or closed. Never the default branch or one a worktree has
//	                  checked out. Remote branches only with
//	                  --prune-remote-branches, when their PR is merged or closed.
//	xcode derived     each folder inside derived-data-dir (default
//	data              ~/Library/Developer/Xcode/DerivedData, which must be named
//	                  DerivedData), judged on its own. A project folder stays while
//	                  a running xcodebuild works on its project (the -project or
//	                  -workspace it names, or its working folder, against the
//	                  folder's info.plist WorkspacePath), while a process names a
//	                  path inside it, and while it changed within
//	                  scratch-idle-minutes (30 under deep pressure). The shared
//	                  caches and folders without a readable info.plist stay while
//	                  any Xcode build or test runner runs; a run that cannot be
//	                  tied to a project keeps every project folder. A booted
//	                  simulator alone keeps nothing, and simulators are never
//	                  touched.
//	android build     Gradle and Kotlin daemons whose CPU time does not advance
//	leftovers         over a 2-second sample within the sweep are stopped
//	                  while no Gradle build and no Android Studio, IntelliJ or
//	                  other IDE client runs: gradle --stop of the
//	                  daemon's own version, SIGTERM for Kotlin, never SIGKILL. In
//	                  ~/.gradle/caches, build-cache files, transforms-* and jars-*
//	                  entries, and per-version caches unchanged for 30 days (7
//	                  under deep pressure) are removed while no build or IDE runs and
//	                  no daemon's CPU time advances during the sample;
//	                  modules-2 and wrapper/ are never touched.
//	leaked helpers    the npm exec @coding-solo/godot-mcp launcher and its sh and
//	                  node children, older than 24 hours with no live agent, app,
//	                  multiplexer, or firstmate process above them, get SIGTERM.
//	disk pressure     sweep and report first print "pressure:" for / against the
//	                  alarm and the spawn floor (min-disk-gb in
//	                  config/lane-capacity). Under the alarm, the DerivedData and
//	                  Android steps queue for the heavy-job slot
//	                  (bin/fm-heavy-slot.sh acquire, at most
//	                  heavy-slot-wait-minutes) and are skipped when it stays busy;
//	                  under the floor they also use the tighter limits above.
//	temp build        folders directly under tmp-root (default /private/tmp)
//	folders           holding Xcode, Gradle, or Cargo build output, and
//	                  puppeteer_dev_chrome_profile-* profiles, when idle for
//	                  scratch-idle-minutes, named by no process command line or
//	                  working directory, and not a mount point or holding one.
//	mounted images    disk images mounted under tmp-root or scratch-root are
//	                  listed with mount point, backing image, and size. Sweep
//	                  runs hdiutil detach (no force) only when lsof shows no
//	                  open files, the owning scratch session is not live, and
//	                  the image is idle; the image file is removed only when it
//	                  is under tmp-root or scratch-root.
//	lavish sessions   open Lavish sessions whose board file no longer exists are
//	                  ended through the Lavish server.
//	agent history     Claude and Codex sessions older than history-max-age-days
//	                  (14) and Antigravity's older than
//	                  antigravity-history-max-age-days (7) are packed into one
//	                  tar per tool under history-dir (default
//	                  /Volumes/piworm/firstmate-history-archive), read back and
//	                  verified, then removed locally. An unmounted share keeps
//	                  everything. Claude's per-project memory is never touched.
//
//	ios simulators    iOS devices outside the simulator-keep list are deleted
//	                  and kept ones erased, with xcrun simctl only, never while
//	                  any device is booted or an xcodebuild or test runner runs.
//	                  The CoreSimulator size is shown against simulator-budget-gb.
//	run copies        no-mistakes worktrees of runs it reports as completed,
//	                  failed, or cancelled, idle for scratch-idle-minutes and
//	                  named by no process. Its repo mirrors stay.
//	emergency         with reserve-gb or reserve-file set, the reserve file is
//	reserve           recreated once free space is at least its size plus the
//	                  alarm plus 2 GB.
//
// report lists the same cleanup items as candidates; only sweep --yes acts.
// Videos are never deleted: they are moved under <archive>/videos/, and when
// that is not possible the item holding them stays. Simulator folders are changed
// only through simctl as above, and keep list paths are never touched. An absent or unmounted archive keeps every item
// that needs it.
//
// Config under $FM_HOME/config (all optional; docs/configuration.md "Disk
// hygiene thresholds"):
//
//	disk-thresholds   internal <mount-path> <gb>   (absent or "internal auto": / at the spawn floor
//	                                                plus the 5 GB kept minimum, bin/fm-disk-limits-lib.sh)
//	                  external <mount-path> <gb>   (absent: /Volumes/Mac Extended 5)
//	                  internal-threshold-gb <n>    (compat: threshold for /)
//	                  external-volumes: <path> <gb> (compat)
//	hygiene           runner-work-root, archive-dir, evidence-dir,
//	                  evidence-max-age-days, scratch-root, scratch-idle-minutes,
//	                  tmp-root, derived-data-dir, no-mistakes-worktrees-dir,
//	                  simulator-keep, simulator-budget-gb, heavy-slot-wait-minutes,
//	                  reserve-gb, reserve-file, emergency-pause
//	hygiene-keep      one path per line that sweep never touches
//
// The disk-limit ladder behind the alarm default and the emergency level is owned by
// bin/fm-disk-limits-lib.sh, which this command asks rather than reimplements.
// It finds that file from FM_ROOT_OVERRIDE, else from its own location.
package main

import (
	"os"

	"github.com/firstmate/firstmate/internal/hygiene"
)

func main() {
	os.Exit(hygiene.Main(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}
