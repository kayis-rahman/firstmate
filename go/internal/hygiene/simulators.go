package hygiene

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// ---- iOS simulator devices ----

type simDevice struct {
	Name, UDID, State, Runtime string
	DataPathSize               int64
}

// testRunProc is a process line that means a simulator test run or Xcode build
// is live.
var testRunProc = regexp.MustCompile(`(^|[\s/])(xcodebuild|xctest|XCTRunner)(\s|$)|-Runner\.app/`)

// ParseSimDevices reads "xcrun simctl list devices -j".
func ParseSimDevices(out []byte) ([]simDevice, error) {
	var list struct {
		Devices map[string][]simDevice
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("unreadable simctl list: %w", err)
	}
	var devices []simDevice
	for runtime, ds := range list.Devices {
		for _, d := range ds {
			d.Runtime = runtime
			devices = append(devices, d)
		}
	}
	sort.Slice(devices, func(i, j int) bool {
		a, b := devices[i], devices[j]
		return a.Name < b.Name || a.Name == b.Name && a.UDID < b.UDID
	})
	return devices, nil
}

// simulatorsIdle lists the devices, with the reason none may be touched: any
// booted device, or a live Xcode build or test runner.
func simulatorsIdle() ([]simDevice, string) {
	out, err := exec.Command("xcrun", "simctl", "list", "devices", "-j").Output()
	if err != nil {
		return nil, fmt.Sprintf("simctl could not list devices: %v", err)
	}
	devices, err := ParseSimDevices(out)
	if err != nil {
		return nil, err.Error()
	}
	for _, d := range devices {
		if d.State != "Shutdown" {
			return nil, fmt.Sprintf("%s is %s", d.Name, strings.ToLower(d.State))
		}
	}
	live, err := liveProcessText()
	if err != nil {
		return nil, err.Error()
	}
	if testRunProc.MatchString(live) {
		return nil, "xcodebuild or a test runner is running"
	}
	return devices, ""
}

// sweepSimulators deletes the iOS devices outside the keep list and erases the
// kept ones, only through simctl.
func (e *env) sweepSimulators() {
	if _, err := exec.LookPath("xcrun"); err != nil {
		fmt.Fprintln(e.out, "skip simulators: xcrun is not installed")
		return
	}
	store := filepath.Join(e.userHome, "Library", "Developer", "CoreSimulator")
	size, note := diskBytes(store), ""
	if size > int64(e.settings.SimulatorBudgetGB)*gb {
		note = " (over budget)"
	}
	fmt.Fprintf(e.out, "CoreSimulator %s size=%s budget=%dGB%s\n", store, human(size), e.settings.SimulatorBudgetGB, note)
	devices, why := simulatorsIdle()
	if why != "" {
		fmt.Fprintf(e.out, "skip simulators: %s\n", why)
		return
	}
	for _, d := range devices {
		if !strings.Contains(d.Runtime, "SimRuntime.iOS-") {
			continue
		}
		verb, done := "delete", "deleted"
		if slices.Contains(e.settings.SimulatorKeep, d.Name) {
			verb, done = "erase", "erased"
		}
		label := fmt.Sprintf("simulator %s (%s) size=%s", d.Name, d.UDID, human(d.DataPathSize))
		if !e.yes {
			fmt.Fprintf(e.out, "would %s %s\n", verb, label)
			e.freed += d.DataPathSize
			continue
		}
		// Checked again for each device: a test run can start during the sweep.
		if _, why := simulatorsIdle(); why != "" {
			fmt.Fprintf(e.out, "skip %s: %s\n", label, why)
			continue
		}
		if out, err := run(5*time.Minute, "/", "xcrun", "simctl", verb, d.UDID); err != nil {
			fmt.Fprintf(e.out, "skip %s: simctl %s failed: %s\n", label, verb, strings.TrimSpace(out))
			continue
		}
		fmt.Fprintf(e.out, "%s %s\n", done, label)
		e.freed += d.DataPathSize
	}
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
