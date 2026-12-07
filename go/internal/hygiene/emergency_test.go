package hygiene

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPauseTargets(t *testing.T) {
	procs := ParsePS(`
  100     1 Ss   Mon Dec  7 10:00:00 2026     /Applications/Xcode.app/Contents/Developer/usr/bin/xcodebuild
  101   100 S    Mon Dec  7 10:00:01 2026     /x/SWBBuildService
  102   101 R    Mon Dec  7 10:00:02 2026     /x/swift-frontend
  200     1 S    Mon Dec  7 10:00:03 2026     /Users/u/Library/Developer/CoreSimulator/Devices/A/data/WoolUITests-Runner.app/WoolUITests-Runner
  300     1 S    Mon Dec  7 10:00:04 2026     /bin/zsh
  400     1 S    Mon Dec  7 10:00:05 2026     /opt/actions-runner/bin/Runner.Worker
  500     1 S    Mon Dec  7 10:00:06 2026     /x/some-Runner
  600     1 S    Mon Dec  7 10:00:07 2026     /R/iOS 27.0.simruntime/usr/bin/xctest
`)
	var got []int
	for _, p := range PauseTargets(procs) {
		got = append(got, p.pid)
	}
	if want := []int{100, 101, 102, 200, 600}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if procs[0].start != "Mon Dec  7 10:00:00 2026" {
		t.Errorf("start %q", procs[0].start)
	}
}

func TestReserveOnlyRecognisesItsOwnFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "reserve")
	if err := writeReserve(p, 3<<20+5); err != nil {
		t.Fatal(err)
	}
	if size, ok := reserveSize(p); !ok || size != 3<<20+5 {
		t.Fatalf("size=%d ok=%v", size, ok)
	}
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{other, link, dir, filepath.Join(dir, "absent")} {
		if _, ok := reserveSize(q); ok {
			t.Errorf("%s taken for a reserve", q)
		}
	}
}

func TestEmergencySettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hygiene")
	load := func(text string) (Settings, error) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return LoadSettings(path, "/h", "")
	}
	s, err := load("")
	if err != nil || s.ReserveGB != 0 || s.EmergencyPause || s.SimulatorBudgetGB != 8 || !reflect.DeepEqual(s.SimulatorKeep, []string{"iPhone 18 Pro", "iPhone 17"}) {
		t.Fatalf("defaults: %+v %v", s, err)
	}
	s, err = load("reserve-file ~/r\nemergency-pause yes\nsimulator-keep \"iPhone SE\"\nsimulator-budget-gb 12\n")
	if err != nil || s.ReserveGB != 2 || s.ReserveFile != "/h/r" || !s.EmergencyPause || s.SimulatorBudgetGB != 12 || !reflect.DeepEqual(s.SimulatorKeep, []string{"iPhone SE"}) {
		t.Fatalf("set: %+v %v", s, err)
	}
	for _, bad := range []string{"reserve-gb lots", "reserve-gb -1", "reserve-gb NaN", "emergency-pause on", "simulator-keep"} {
		if _, err := load(bad + "\n"); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
