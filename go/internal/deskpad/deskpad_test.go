package deskpad

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var screens = []Display{
	{Name: "VP2768a (1)", X: 0, Y: 0, W: 2560, H: 1440},
	{Name: "VP2768a (2)", X: 2560, Y: 101, W: 2560, H: 1440},
	{Name: DeskPadName, X: -3360, Y: 0, W: 3360, H: 2100},
}

func TestFindDeskPadByNameNotIndex(t *testing.T) {
	// The 6 Dec regression: DeskPad listed first, last, or in the middle.
	for _, order := range [][]int{{0, 1, 2}, {2, 0, 1}, {1, 2, 0}} {
		var ds []Display
		for _, i := range order {
			ds = append(ds, screens[i])
		}
		d, ok := FindDeskPad(ds)
		if !ok || d.Name != DeskPadName {
			t.Fatalf("order %v: got %+v %v", order, d, ok)
		}
	}
	if _, ok := FindDeskPad(screens[:2]); ok {
		t.Fatal("found DeskPad when absent")
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		w    Window
		want Kind
	}{
		{Window{Owner: "Godot"}, KindGodot},
		{Window{Owner: "Simulator"}, KindSimulator},
		{Window{Owner: "qemu-system-aarch64"}, KindEmulator},
		{Window{Owner: "Blender"}, KindBlender},
		{Window{Owner: "Google Chrome for Testing"}, KindBrowser},
		{Window{Owner: "Google Chrome", Cmdline: "chrome --remote-debugging-port=9222"}, KindBrowser},
		{Window{Owner: "Google Chrome", Cmdline: "chrome --user-data-dir=/tmp/x"}, KindBrowser},
		{Window{Owner: "Google Chrome", Cmdline: "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"}, KindNone},
		{Window{Owner: "Finder"}, KindNone},
	}
	for _, c := range cases {
		if got := Classify(c.w); got != c.want {
			t.Errorf("%+v: got %q want %q", c.w, got, c.want)
		}
	}
}

func TestOffenders(t *testing.T) {
	ws := []Window{
		{ID: 3, PID: 3, Owner: "Godot", X: 100, Y: 100, W: 800, H: 600},      // physical 1
		{ID: 1, PID: 1, Owner: "Godot", X: -3000, Y: 100, W: 800, H: 600},    // DeskPad
		{ID: 2, PID: 2, Owner: "Simulator", X: 3000, Y: 200, W: 400, H: 800}, // physical 2
		{ID: 4, PID: 4, Owner: "Finder", X: 100, Y: 100, W: 800, H: 600},     // not a test app
		{ID: 5, PID: 5, Owner: "Blender", X: -200, Y: 100, W: 600, H: 400},   // straddles: mostly DeskPad? 200px on DeskPad, 400 on physical
	}
	offs, dp, ok := Offenders(ws, screens)
	if !ok || dp.Name != DeskPadName {
		t.Fatal("deskpad not resolved")
	}
	var ids []int
	for _, o := range offs {
		ids = append(ids, o.Window.ID)
	}
	if len(ids) != 3 || ids[0] != 2 || ids[1] != 3 || ids[2] != 5 {
		t.Fatalf("offenders %v", ids)
	}
	if _, _, ok := Offenders(ws, screens[:2]); ok {
		t.Fatal("must report DeskPad absent")
	}
}

func TestTargetCentersAndClamps(t *testing.T) {
	dp := screens[2]
	x, y := Target(Window{W: 800, H: 600}, dp)
	if x != -3360+1280 || y != 750 {
		t.Fatalf("center %v,%v", x, y)
	}
	x, y = Target(Window{W: 5000, H: 3000}, dp)
	if x != dp.X || y != dp.Y {
		t.Fatalf("clamp %v,%v", x, y)
	}
}

func TestAttributeAndLoadTasks(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "alpha-v1.meta"), []byte("worktree=/wt/alpha\ntasktmp=/tmp/fm-alpha-v1\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "beta-v1.meta"), []byte("worktree=/wt/alpha/nested\n"), 0o644)
	ts := LoadTasks(dir)
	if len(ts) != 2 {
		t.Fatalf("tasks %v", ts)
	}
	got := Attribute([]string{"godot --path /wt/alpha/nested/game", "zsh"}, ts)
	if got != "beta-v1" {
		t.Fatalf("longest path must win, got %q", got)
	}
	if got := Attribute([]string{"godot --path /elsewhere"}, ts); got != "" {
		t.Fatalf("unrelated got %q", got)
	}
}

func TestStatusLine(t *testing.T) {
	o := Offender{Window: Window{PID: 7, Title: "Ironveil"}, Kind: KindGodot, On: Display{Name: "VP2768a (1)"}}
	l := StatusLine(o, 1700000000, true, "")
	for _, want := range []string{"working [at=1700000000]:", "deskpad-guard warning", "VP2768a (1)", "moved to DeskPad Display without taking focus"} {
		if !strings.Contains(l, want) {
			t.Errorf("missing %q in %q", want, l)
		}
	}
	if l := StatusLine(o, 1, false, "accessibility denied"); !strings.Contains(l, "could not move") {
		t.Errorf("unmoved line %q", l)
	}
}
