// fm-deskpad-guard keeps worker test windows on the DeskPad display.
//
//	fm-deskpad-guard check --state DIR [--dry-run] [--close-unmovable]   one guard pass
//	fm-deskpad-guard list                               displays and classified windows
//	fm-deskpad-guard screen-index                       DeskPad's screen index, resolved by name
//	fm-deskpad-guard move PID X Y                       move PID's first window to X,Y (verification aid)
//
// check finds Godot, Simulator, Android emulator, Blender and automation
// browser windows that sit on a physical display, moves each to DeskPad
// through the Accessibility API (which never activates the app, so it takes no
// focus), and appends a "working ... deskpad-guard warning" line to the status
// file of the task that owns the window. When the move is refused (the running
// app has no Accessibility permission) --close-unmovable closes a window owned
// by a live task instead of leaving it on a physical screen. Each window is reported once. It
// always exits 0 so a watcher check never fails because of it; every event is
// one stdout line.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/firstmate/firstmate/internal/deskpad"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: fm-deskpad-guard check|list|screen-index")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "check":
		os.Exit(check(os.Args[2:]))
	case "list":
		os.Exit(list())
	case "screen-index":
		os.Exit(screenIndex())
	case "move":
		os.Exit(move(os.Args[2:]))
	default:
		fmt.Fprintln(os.Stderr, "unknown command:", os.Args[1])
		os.Exit(2)
	}
}

func screenIndex() int {
	ds, err := deskpad.Displays()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	for i, d := range ds {
		if d.Name == deskpad.DeskPadName {
			fmt.Println(i)
			return 0
		}
	}
	fmt.Fprintf(os.Stderr, "%s not found\n", deskpad.DeskPadName)
	return 1
}

func move(args []string) int {
	if len(args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: fm-deskpad-guard move PID X Y")
		return 2
	}
	pid, _ := strconv.Atoi(args[0])
	x, _ := strconv.ParseFloat(args[1], 64)
	y, _ := strconv.ParseFloat(args[2], 64)
	ws, err := windows()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	for _, w := range ws {
		if w.PID == pid {
			if err := deskpad.Move(w, x, y); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
			return 0
		}
	}
	fmt.Fprintln(os.Stderr, "no window for pid", pid)
	return 1
}

func windows() ([]deskpad.Window, error) {
	ws, err := deskpad.Windows()
	if err != nil {
		return nil, err
	}
	for i := range ws {
		if a := deskpad.Ancestry(ws[i].PID); len(a) > 0 {
			ws[i].Cmdline = a[0]
		}
	}
	return ws, nil
}

func list() int {
	ds, _ := deskpad.Displays()
	ws, err := windows()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	for _, d := range ds {
		fmt.Printf("display %q %.0f,%.0f %.0fx%.0f\n", d.Name, d.X, d.Y, d.W, d.H)
	}
	for _, w := range ws {
		on, _ := deskpad.DisplayOf(w, ds)
		fmt.Printf("window id=%d pid=%d owner=%q title=%q on=%q kind=%q\n", w.ID, w.PID, w.Owner, w.Title, on.Name, deskpad.Classify(w))
	}
	return 0
}

func check(args []string) int {
	state, dry := "", false
	var extra []string
	closeUnmovable := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--state":
			i++
			if i < len(args) {
				state = args[i]
			}
		case "--dry-run":
			dry = true
		case "--close-unmovable":
			closeUnmovable = true
		case "--owner": // verification aid: also treat this app's windows as test windows (dry run only)
			i++
			if i < len(args) {
				extra = append(extra, args[i])
			}
		}
	}
	if state == "" {
		fmt.Fprintln(os.Stderr, "check needs --state DIR")
		return 2
	}
	ds, err := deskpad.Displays()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 0
	}
	ws, err := windows()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 0
	}
	for i := range ws {
		for _, e := range extra {
			if dry && ws[i].Owner == e {
				ws[i].Owner = "Godot"
			}
		}
	}
	offs, dp, ok := deskpad.Offenders(ws, ds)
	if !ok {
		if hasTestWindow(ws) {
			fmt.Printf("deskpad-guard: %s display is not present, so test windows cannot be moved; start DeskPad or run the test headless\n", deskpad.DeskPadName)
		}
		return 0
	}
	recPath := filepath.Join(state, ".deskpad-guard")
	seen := readRecord(recPath)
	now := map[string]bool{}
	tasks := deskpad.LoadTasks(state)
	for _, o := range offs {
		key := fmt.Sprintf("%d:%d", o.Window.PID, o.Window.ID)
		now[key] = true
		if seen[key] {
			continue
		}
		o.Task = deskpad.Attribute(deskpad.Ancestry(o.Window.PID), tasks)
		moved, reason := false, "dry run"
		if !dry {
			x, y := deskpad.Target(o.Window, dp)
			if err := deskpad.Move(o.Window, x, y); err != nil {
				reason = err.Error()
			} else {
				moved = true
			}
		}
		closed := false
		if !moved && !dry && closeUnmovable && o.Task != "" {
			// Last resort of the captain's rule ("move it to DeskPad or close it"):
			// only a window owned by a live task is ever closed, never the captain's own app.
			closed = syscall.Kill(o.Window.PID, syscall.SIGTERM) == nil
		}
		line := deskpad.StatusLine(o, time.Now().Unix(), moved, reason)
		if closed {
			line += "; closed it instead (SIGTERM)"
			seen[key] = false
		}
		who := o.Task
		if who == "" {
			who = "unattributed"
		}
		fmt.Printf("deskpad-guard [task=%s]: %s\n", who, strings.SplitN(line, ": ", 2)[1])
		if o.Task != "" && !dry {
			appendStatus(filepath.Join(state, o.Task+".status"), line)
		}
		if !moved {
			// Remember failures so a window that cannot be moved warns once, not every poll.
			seen[key] = true
		}
	}
	// Keep only keys still offending: a moved window leaves the set, a closed one is forgotten.
	for k := range seen {
		if !now[k] {
			delete(seen, k)
		}
	}
	if !dry {
		writeRecord(recPath, seen)
	}
	return 0
}

func hasTestWindow(ws []deskpad.Window) bool {
	for _, w := range ws {
		if deskpad.Classify(w) != deskpad.KindNone {
			return true
		}
	}
	return false
}

func readRecord(p string) map[string]bool {
	m := map[string]bool{}
	b, err := os.ReadFile(p)
	if err != nil {
		return m
	}
	for _, l := range strings.Fields(string(b)) {
		m[l] = true
	}
	return m
}

func writeRecord(p string, m map[string]bool) {
	var sb strings.Builder
	for k := range m {
		sb.WriteString(k + "\n")
	}
	_ = os.WriteFile(p, []byte(sb.String()), 0o600)
}

func appendStatus(p, line string) {
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}
