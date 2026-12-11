package hygiene

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// repoRoot is this repository's root, where bin/fm-disk-limits-lib.sh lives.
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func TestDiskLadderFloor(t *testing.T) {
	root, config := repoRoot(t), t.TempDir()
	l, err := diskLadder(root, config)
	if err != nil || l.floor != 10 || l.alarm != 15 || l.kept != 5 {
		t.Fatalf("defaults: %+v %v", l, err)
	}
	put(t, filepath.Join(config, "lane-capacity"), "4\nmin-disk-gb 12.5 # floor\n")
	if l, err = diskLadder(root, config); err != nil || l.floor != 13 || l.alarm != 18 {
		t.Fatalf("a fractional floor rounds up and moves the alarm: %+v %v", l, err)
	}
	put(t, filepath.Join(config, "lane-capacity"), "min-disk-gb lots\n")
	if l, err = diskLadder(root, config); err != nil || l.floor != 10 {
		t.Fatalf("a malformed floor falls back: %+v %v", l, err)
	}
}

func TestAssessLevels(t *testing.T) {
	for _, tc := range []struct {
		free  int64
		want  level
		known bool
	}{{40, levelOK, true}, {15, levelOK, true}, {14, levelLow, true}, {10, levelLow, true}, {9, levelDeep, true}, {0, levelOK, false}} {
		e, out := testEnv(t, false)
		e.ladder = ladder{alarm: 15, emergency: 3, kept: 5, floor: 10}
		e.thresholds = []Threshold{{"/", 15}}
		e.freeFn = func(string) (int64, bool) { return tc.free * gb, tc.known }
		e.assess()
		if e.level != tc.want {
			t.Errorf("free %dGB: level %v want %v\n%s", tc.free, e.level, tc.want, out)
		}
	}
	// A pinned internal threshold is the alarm; the floor stays the spawn floor.
	e, out := testEnv(t, false)
	e.ladder = ladder{alarm: 15, floor: 10}
	e.thresholds = []Threshold{{"/", 30}}
	e.freeFn = func(string) (int64, bool) { return 25 * gb, true }
	e.assess()
	if e.level != levelLow || !strings.Contains(out.String(), "pressure: / free=25.0GB alarm=30GB floor=10GB level=low") {
		t.Errorf("pinned alarm: %v\n%s", e.level, out)
	}
}

func TestIdleWindow(t *testing.T) {
	e, _ := testEnv(t, false)
	for lv, want := range map[level]int{levelOK: 120, levelLow: 120, levelDeep: 30} {
		e.level = lv
		if got := int(e.idleWindow().Minutes()); got != want {
			t.Errorf("%v: %d min want %d", lv, got, want)
		}
	}
	e.settings.ScratchIdleMin = 10
	e.level = levelDeep
	if int(e.idleWindow().Minutes()) != 10 {
		t.Error("deep pressure must never widen a shorter configured window")
	}
}

// slotStub installs a bin/fm-heavy-slot.sh that logs every call and acquires or times out.
func slotStub(t *testing.T, e *env, acquireExit int) string {
	t.Helper()
	e.root = t.TempDir()
	log := filepath.Join(e.root, "calls.log")
	script := filepath.Join(e.root, "bin", "fm-heavy-slot.sh")
	put(t, script, "#!/bin/sh\necho \"$*\" >> '"+log+"'\nif [ \"$1\" = acquire ]; then\n  [ "+strconv.Itoa(acquireExit)+" -eq 0 ] && echo TOKEN-1 && exit 0\n  echo 'fm-heavy-slot: timed out' >&2; exit "+strconv.Itoa(acquireExit)+"\nfi\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	return log
}

func TestQuietWindow(t *testing.T) {
	e, out := testEnv(t, true)
	e.settings.HeavySlotWaitMin = 7
	log := slotStub(t, e, 0)

	e.level = levelOK
	if ok, release := e.quietWindow(); !ok {
		t.Fatal("room to spare must not block")
	} else {
		release()
	}
	if exists(log) {
		t.Fatal("queued for the slot with room to spare")
	}

	e.level = levelLow
	ok, release := e.quietWindow()
	if !ok || !strings.Contains(out.String(), "heavy slot: acquired") {
		t.Fatalf("not acquired:\n%s", out)
	}
	release()
	calls, _ := os.ReadFile(log)
	want := "acquire hygiene --timeout 7m --pid " + strconv.Itoa(os.Getpid()) + "\nrelease TOKEN-1\n"
	if string(calls) != want {
		t.Errorf("calls %q want %q", calls, want)
	}
}

func TestQuietWindowTimesOutAndSkips(t *testing.T) {
	e, out := testEnv(t, true)
	e.settings.HeavySlotWaitMin = 3
	log := slotStub(t, e, 75)
	e.level = levelDeep
	ok, release := e.quietWindow()
	release()
	if ok || !strings.Contains(out.String(), "skip build-cache cleanup: the heavy slot stayed busy for 3 min") {
		t.Fatalf("timeout not reported:\n%s", out)
	}
	if calls, _ := os.ReadFile(log); strings.Contains(string(calls), "release") {
		t.Errorf("released a slot never held: %q", calls)
	}
}

func TestQuietWindowDryRunAndOff(t *testing.T) {
	e, out := testEnv(t, false)
	e.settings.HeavySlotWaitMin = 10
	log := slotStub(t, e, 0)
	e.level = levelLow
	if ok, _ := e.quietWindow(); !ok || !strings.Contains(out.String(), "heavy slot: would queue for it (up to 10 min)") || exists(log) {
		t.Fatalf("a dry run must only say it would queue:\n%s", out)
	}
	e.yes = true
	e.settings.HeavySlotWaitMin = 0
	out.Reset()
	if ok, _ := e.quietWindow(); !ok || !strings.Contains(out.String(), "not queued (heavy-slot-wait-minutes is 0)") || exists(log) {
		t.Fatalf("0 must turn queueing off:\n%s", out)
	}
	out.Reset()
	e.settings.HeavySlotWaitMin = 10
	e.root = t.TempDir()
	if ok, _ := e.quietWindow(); !ok || !strings.Contains(out.String(), "bin/fm-heavy-slot.sh not found") {
		t.Fatalf("a missing script must be said:\n%s", out)
	}
}

func TestHeavySlotSetting(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "hygiene")
	if s, _ := LoadSettings(f, d, ""); s.HeavySlotWaitMin != 10 {
		t.Fatalf("default: %d", s.HeavySlotWaitMin)
	}
	put(t, f, "heavy-slot-wait-minutes 25\n")
	if s, err := LoadSettings(f, d, ""); err != nil || s.HeavySlotWaitMin != 25 {
		t.Fatalf("%+v %v", s, err)
	}
	put(t, f, "heavy-slot-wait-minutes soon\n")
	if _, err := LoadSettings(f, d, ""); err == nil {
		t.Error("accepted a non-number")
	}
}
