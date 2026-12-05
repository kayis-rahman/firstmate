// Command fm-hygiene is proactive disk and finished-work hygiene for a firstmate
// home. bin/fm-go-pilot-build.sh builds it to bin/go-pilot/hygiene, which every
// caller runs directly; the logic is in go/internal/hygiene.
//
// Usage:
//
//	fm-hygiene report [--treehouse-root PATH]
//	fm-hygiene sweep  [--yes] [--archive-builds] [--treehouse-root PATH]
//	fm-hygiene alarms
//
// alarms: read-only and cheap (df only), for bin/fm-watch.sh's early warning.
//
//	One tab-separated line per configured mount that is short of room:
//	  low<TAB>mount<TAB>message   free space is under its threshold
//	  near<TAB>mount              at or over it, by less than 2 GB
//	A clear or unavailable mount prints nothing.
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
//	scratch           worker session folders under /private/tmp/claude-<uid>/s
//	                  (scratch-root overrides) whose session is no longer live:
//	                  no process names the folder in its command line or working
//	                  directory and nothing in it changed within
//	                  scratch-idle-minutes (default 120). Videos move to the
//	                  archive like any other removal.
//	tool caches       the npm cache, the Go build cache, and the Homebrew
//	                  download cache, each cleaned with the tool's own command
//	                  (npm cache clean --force, go clean -cache, brew cleanup
//	                  --prune=all) and listed with its size first.
//	runner caches     .gocache and .gomodcache folders under the runner work
//	                  roots, never while that runner has a Runner.Worker.
//	run evidence      no-mistakes evidence folders untouched for longer than the
//	                  age limit, only for runs no-mistakes itself reports as
//	                  completed, failed, or cancelled.
//	task data         for a task that is done or gone from the markdown backlog
//	                  and has no state/<id>.meta: everything except top-level
//	                  .md files is packed into <archive>/data/<id>.tar, read
//	                  back and verified, then the originals are removed.
//	build output      build, simbuild*, and DerivedData* folders inside the
//	                  archive's finished-task folders. Listed as an offer;
//	                  removed only with --archive-builds --yes.
//
// Videos are never deleted: they are moved under <archive>/videos/, and when
// that is not possible the item holding them stays. Simulator folders and keep
// list paths are never touched. An absent or unmounted archive keeps every item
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
//	                  evidence-max-age-days, scratch-root, scratch-idle-minutes
//	hygiene-keep      one path per line that sweep never touches
//
// The disk-limit ladder behind the alarm default is owned by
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
