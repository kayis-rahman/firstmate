// Package deskpad finds worker-launched test windows that sit on a physical
// display and moves them to the DeskPad virtual display.
//
// Captain rule: every window a worker opens for testing (Godot, Simulator,
// Android emulator, Blender, headed automation browser) belongs on the DeskPad
// display, never a physical monitor. DeskPad is always resolved by its display
// name, never by an index, because the NSScreen order shifts when monitors
// sleep, wake or are re-plugged.
//
// This file is the portable decision logic; the macOS window plumbing lives in
// darwin.go and is the only part that needs cgo.
package deskpad

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DeskPadName is the localized display name DeskPad registers with macOS.
const DeskPadName = "DeskPad Display"

// Display is one active display in CoreGraphics global coordinates (origin at
// the top-left of the primary display, y growing downward).
type Display struct {
	Name       string
	X, Y, W, H float64
}

// Window is one on-screen, normal-layer window.
type Window struct {
	ID         int
	PID        int
	Owner      string
	Title      string
	X, Y, W, H float64
	// Cmdline is the owning process command line, used to tell a worker's
	// automation browser from the captain's own Chrome.
	Cmdline string
}

// Kind names the class of test window, for status lines and tests.
type Kind string

const (
	KindNone      Kind = ""
	KindGodot     Kind = "godot"
	KindSimulator Kind = "simulator"
	KindEmulator  Kind = "android-emulator"
	KindBlender   Kind = "blender"
	KindBrowser   Kind = "headed-browser"
)

// Classify says which kind of worker test window w is, or KindNone.
// The captain's own Google Chrome is not a test window; a Chrome is one only
// when it carries automation flags (remote debugging port or a scratch
// profile), which is how workers start headed browsers.
func Classify(w Window) Kind {
	owner := strings.ToLower(w.Owner)
	switch {
	case owner == "godot" || strings.HasPrefix(owner, "godot "):
		return KindGodot
	case owner == "simulator":
		return KindSimulator
	case strings.HasPrefix(owner, "qemu-system") || owner == "emulator" || strings.Contains(owner, "android emulator"):
		return KindEmulator
	case owner == "blender":
		return KindBlender
	case owner == "google chrome for testing" || owner == "chromium":
		return KindBrowser
	case owner == "google chrome":
		if automationChrome(w.Cmdline) {
			return KindBrowser
		}
	}
	return KindNone
}

func automationChrome(cmd string) bool {
	return strings.Contains(cmd, "--remote-debugging-port") ||
		strings.Contains(cmd, "--remote-debugging-pipe") ||
		strings.Contains(cmd, "--user-data-dir=/tmp/") ||
		strings.Contains(cmd, "--user-data-dir=/private/tmp/") ||
		strings.Contains(cmd, "--enable-automation")
}

// FindDeskPad returns the DeskPad display by name, never by index.
func FindDeskPad(ds []Display) (Display, bool) {
	for _, d := range ds {
		if d.Name == DeskPadName {
			return d, true
		}
	}
	return Display{}, false
}

// DisplayOf returns the display holding the largest share of w, falling back
// to the nearest one when w is off every display.
func DisplayOf(w Window, ds []Display) (Display, bool) {
	best, bestArea := Display{}, -1.0
	for _, d := range ds {
		a := overlap(w, d)
		if a > bestArea {
			best, bestArea = d, a
		}
	}
	return best, bestArea >= 0
}

func overlap(w Window, d Display) float64 {
	x := minF(w.X+w.W, d.X+d.W) - maxF(w.X, d.X)
	y := minF(w.Y+w.H, d.Y+d.H) - maxF(w.Y, d.Y)
	if x <= 0 || y <= 0 {
		return 0
	}
	return x * y
}

// Offender is a test window that sits outside DeskPad.
type Offender struct {
	Window Window
	Kind   Kind
	On     Display
	Task   string // attributed task id, empty when unattributed
}

// Offenders returns the test windows not on the DeskPad display, in stable
// order. ok is false when DeskPad is absent: nothing can be moved then and the
// caller must report it rather than guess a target.
func Offenders(ws []Window, ds []Display) (out []Offender, deskpad Display, ok bool) {
	deskpad, ok = FindDeskPad(ds)
	if !ok {
		return nil, Display{}, false
	}
	for _, w := range ws {
		k := Classify(w)
		if k == KindNone {
			continue
		}
		on, found := DisplayOf(w, ds)
		if found && on.Name == DeskPadName {
			continue
		}
		out = append(out, Offender{Window: w, Kind: k, On: on})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Window.ID < out[j].Window.ID })
	return out, deskpad, true
}

// Target returns the top-left position that places w on DeskPad: the window
// is centered on DeskPad and, when larger than DeskPad, pinned to its origin.
func Target(w Window, dp Display) (x, y float64) {
	x = dp.X + (dp.W-w.W)/2
	y = dp.Y + (dp.H-w.H)/2
	if x < dp.X {
		x = dp.X
	}
	if y < dp.Y {
		y = dp.Y
	}
	return x, y
}

// Task is a live worker task the guard can name in a warning.
type Task struct {
	ID       string
	Worktree string
	TaskTmp  string
}

// LoadTasks reads state/*.meta for task id, worktree and tasktmp.
func LoadTasks(stateDir string) []Task {
	metas, _ := filepath.Glob(filepath.Join(stateDir, "*.meta"))
	sort.Strings(metas)
	var ts []Task
	for _, m := range metas {
		b, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		t := Task{ID: strings.TrimSuffix(filepath.Base(m), ".meta")}
		for _, line := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			switch k {
			case "worktree":
				t.Worktree = strings.TrimSpace(v)
			case "tasktmp":
				t.TaskTmp = strings.TrimSpace(v)
			}
		}
		ts = append(ts, t)
	}
	return ts
}

// Attribute names the task whose worktree, scratch dir or id appears in any of
// the given command lines (the window owner and its ancestors). The longest
// matching path wins so a nested worktree is not shadowed by its parent.
func Attribute(cmdlines []string, ts []Task) string {
	best, bestLen := "", 0
	for _, c := range cmdlines {
		for _, t := range ts {
			for _, p := range []string{t.Worktree, t.TaskTmp, "/" + t.ID + "/", "/" + t.ID + " ", "/" + t.ID + "."} {
				if len(p) < 4 || p == "/" {
					continue
				}
				if strings.Contains(c, p) && len(p) > bestLen {
					best, bestLen = t.ID, len(p)
				}
			}
		}
	}
	return best
}

// StatusLine is the warning appended to a task's status file. It is a
// nonterminal "working" line: the worker keeps going, firstmate gets a
// supervisor-visible record that its test window was off DeskPad.
func StatusLine(o Offender, epoch int64, moved bool, reason string) string {
	what := fmt.Sprintf("%s window %q (pid %d) was on %q", o.Kind, o.Window.Title, o.Window.PID, o.On.Name)
	if moved {
		return fmt.Sprintf("working [at=%d]: deskpad-guard warning: %s; moved to %s without taking focus", epoch, what, DeskPadName)
	}
	return fmt.Sprintf("working [at=%d]: deskpad-guard warning: %s; could not move it to %s (%s)", epoch, what, DeskPadName, reason)
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
