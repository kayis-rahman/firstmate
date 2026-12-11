package hygiene

import (
	"fmt"
	"path/filepath"
	"regexp"
	"time"
)

// ---- iOS simulators ----

// testRunProc is a process line that means a simulator test run or Xcode build
// is live.
var testRunProc = regexp.MustCompile(`(^|[\s/])(xcodebuild|xctest|XCTRunner)(\s|$)|-Runner\.app/`)

// sweepSimulators only reports the CoreSimulator size against its budget. It
// never runs simctl and never changes a simulator device or runtime, whatever
// the config says: the shared simulators are reused for testing.
func (e *env) sweepSimulators() {
	store := filepath.Join(e.userHome, "Library", "Developer", "CoreSimulator")
	size, note := diskBytes(store), ""
	if size > int64(e.settings.SimulatorBudgetGB)*gb {
		note = " (over budget)"
	}
	fmt.Fprintf(e.out, "CoreSimulator %s size=%s budget=%dGB%s\n", store, human(size), e.settings.SimulatorBudgetGB, note)
	fmt.Fprintln(e.out, "simulators and runtimes are never changed by the sweep")
}

// ---- no-mistakes run copies ----

// sweepRunCopies removes the working copy of a run no-mistakes reports as ended
// (no-mistakes has no command for this), when nothing names or recently changed
// it. The repo mirrors are never touched.
func (e *env) sweepRunCopies() {
	root := e.settings.WorktreesDir
	var paths []string
	for _, repo := range entries(root) {
		for _, id := range entries(filepath.Join(root, repo)) {
			paths = append(paths, filepath.Join(root, repo, id))
		}
	}
	if len(paths) == 0 {
		return
	}
	live, err := liveProcessText()
	if err != nil {
		fmt.Fprintf(e.out, "skip run copies %s: %v\n", root, err)
		return
	}
	idle := time.Duration(e.settings.ScratchIdleMin) * time.Minute
	for _, p := range paths {
		id := filepath.Base(p)
		why := ""
		if e.keep.Blocks(p) {
			why = "kept by keep list"
		} else if why = ScratchVerdict(p, live, newest(p), idle, time.Now(), e.cwd, e.root); why == "" {
			if why = ScratchVerdict(resolved(p), live, time.Time{}, 0, time.Now()); why == "" {
				out, err := run(time.Minute, "/", "no-mistakes", "axi", "status", "--run", id)
				why = RunFinished(out, id)
				if err != nil {
					why = "no-mistakes could not confirm the run"
				}
			}
		}
		if why != "" {
			fmt.Fprintf(e.out, "skip run copy %s: %s\n", p, why)
			continue
		}
		e.drop("run copy", p, filepath.Join(e.settings.ArchiveDir, "videos", "run-copies", id))
	}
}
