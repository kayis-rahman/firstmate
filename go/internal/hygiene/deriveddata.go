package hygiene

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ---- Xcode DerivedData, one project folder at a time ----

// xcodeUse is what the live Xcode builds and test runs are working on.
type xcodeUse struct {
	named    []string // absolute project and workspace paths xcodebuild runs name
	cwds     []string // working folders of runs that name no absolute project
	loose    string   // why a live build or test run cannot be tied to a project; "" when each can
	building bool     // an xcodebuild or test runner is live at all
}

var (
	projectFlag  = regexp.MustCompile(`\s-(?:project|workspace)\s+(\S.*?)(?:\s+-\S|$)`)
	workspaceKey = regexp.MustCompile(`<key>WorkspacePath</key>\s*<string>([^<]*)</string>`)
)

func isXcodebuild(cmd string) bool { return exeBase(cmd) == "xcodebuild" }

func isTestRunner(cmd string) bool {
	switch b := exeBase(cmd); {
	case b == "xctest", b == "XCTRunner":
		return true
	default:
		return strings.HasSuffix(b, "-Runner") && strings.Contains(cmd, "-Runner.app/")
	}
}

// xcodeUseOf reads the process table. A test runner is tied to the xcodebuild
// that drives it, since a simulator test runs under the simulator, not under
// xcodebuild. A build it cannot tie to a project makes loose say why; live is
// the plain command text, the fallback when the table could not be read.
func xcodeUseOf(procs []psProc, cwds map[int]string, live string) xcodeUse {
	var u xcodeUse
	builds, runners := 0, 0
	for _, p := range procs {
		switch {
		case isXcodebuild(p.cmd):
			u.building = true
			builds++
			if m := projectFlag.FindStringSubmatch(p.cmd); m != nil && filepath.IsAbs(m[1]) {
				u.named = append(u.named, filepath.Clean(m[1]))
			} else if cwd := cwds[p.pid]; cwd != "" {
				u.cwds = append(u.cwds, cwd)
			} else {
				u.loose = "a running xcodebuild names no project this sweep can find"
			}
		case isTestRunner(p.cmd):
			u.building = true
			runners++
		}
	}
	switch {
	case runners > 0 && builds == 0:
		u.loose = "a test runner is running with no xcodebuild to name its project"
	case !u.building && testRunProc.MatchString(live):
		u.building, u.loose = true, "a running xcodebuild or test runner could not be read"
	}
	return u
}

// uses names the live run that works on workspace, or "".
func (u xcodeUse) uses(workspace string) string {
	for _, n := range u.named {
		if under(workspace, n) || under(n, workspace) {
			return n
		}
	}
	for _, c := range u.cwds {
		if under(workspace, c) || under(c, workspace) {
			return c
		}
	}
	return ""
}

// ParseWorkspacePath reads the WorkspacePath of a DerivedData info.plist in its
// XML form, or "".
func ParseWorkspacePath(plist string) string {
	if m := workspaceKey.FindStringSubmatch(plist); m != nil {
		return html.UnescapeString(strings.TrimSpace(m[1]))
	}
	return ""
}

// workspacePath is the project or workspace a DerivedData folder was built for,
// from its info.plist (a binary plist is converted with plutil), or "".
func workspacePath(dir string) string {
	p := filepath.Join(dir, "info.plist")
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	if strings.HasPrefix(string(data), "bplist") {
		out, err := run(time.Minute, "/", "plutil", "-convert", "xml1", "-o", "-", p)
		if err != nil {
			return ""
		}
		return ParseWorkspacePath(out)
	}
	return ParseWorkspacePath(string(data))
}

// DerivedDataVerdict returns why one top-level DerivedData entry must stay, or
// "" when it is leftover. workspace is the project the folder was built for ("" for
// the shared caches and anything without a readable info.plist); live is the
// plain command text of every process.
func DerivedDataVerdict(path, workspace string, u xcodeUse, live string, lastChange time.Time, idle time.Duration, now time.Time) string {
	for _, s := range spellings(path) {
		if strings.Contains(live, s+string(filepath.Separator)) {
			return "a process uses it"
		}
	}
	if workspace == "" {
		// Shared by every project, so any live build may be writing it.
		if u.building {
			return "an Xcode build is running"
		}
	} else {
		if u.loose != "" {
			return u.loose
		}
		if n := u.uses(workspace); n != "" {
			return "a running xcodebuild is building " + n
		}
	}
	if now.Sub(lastChange) < idle {
		return fmt.Sprintf("changed within %d min", int(idle.Minutes()))
	}
	return ""
}

// xcodeState reads the live builds and the plain process text.
func (e *env) xcodeState() (xcodeUse, string, error) {
	procs, err := listProcs()
	if err != nil {
		return xcodeUse{}, "", err
	}
	live, err := liveProcessText()
	if err != nil {
		return xcodeUse{}, "", err
	}
	var pids []int
	for _, p := range procs {
		if isXcodebuild(p.cmd) {
			if m := projectFlag.FindStringSubmatch(p.cmd); m == nil || !filepath.IsAbs(m[1]) {
				pids = append(pids, p.pid)
			}
		}
	}
	return xcodeUseOf(procs, procCwds(pids), live), live, nil
}

// sweepDerivedData clears DerivedData, which Xcode rebuilds, one project folder
// at a time: a folder stays while a live xcodebuild or test run works on its
// project, while a process names a path inside it, and while it changed within
// the idle window. Simulators and their devices are never touched.
func (e *env) sweepDerivedData() {
	root := e.settings.DerivedDataDir
	list, _ := os.ReadDir(root)
	if len(list) == 0 {
		return
	}
	// Everything inside may go, so a mistyped setting must not point anywhere else.
	if filepath.Base(root) != "DerivedData" {
		fmt.Fprintf(e.out, "skip derived data %s: not a folder named DerivedData\n", root)
		return
	}
	fmt.Fprintf(e.out, "DerivedData %s size=%s\n", root, human(diskBytes(root)))
	u, live, err := e.xcodeState()
	if err != nil {
		fmt.Fprintf(e.out, "skip derived data %s: %v\n", root, err)
		return
	}
	idle := e.idleWindow()
	for _, d := range list {
		p := filepath.Join(root, d.Name())
		if e.keep.Blocks(p) {
			fmt.Fprintf(e.out, "skip derived data %s: kept by keep list\n", p)
			continue
		}
		ws := ""
		if d.IsDir() {
			ws = workspacePath(p)
		}
		if why := DerivedDataVerdict(p, ws, u, live, newest(p), idle, time.Now()); why != "" {
			fmt.Fprintf(e.out, "skip derived data %s: %s\n", p, why)
			continue
		}
		// Judged again for each folder: a build can start during the sweep.
		if e.yes {
			if u, live, err = e.xcodeState(); err != nil {
				fmt.Fprintf(e.out, "skip derived data %s: %v\n", p, err)
				continue
			}
			if why := DerivedDataVerdict(p, ws, u, live, newest(p), idle, time.Now()); why != "" {
				fmt.Fprintf(e.out, "skip derived data %s: %s\n", p, why)
				continue
			}
		}
		e.drop("derived data", p, filepath.Join(e.settings.ArchiveDir, "videos", "derived-data", d.Name()))
	}
}
