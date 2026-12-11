package heavyslot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultConfigAllowsThreeJobsWithOneSimulatorAndOneEmulator(t *testing.T) {
	c := DefaultConfig()
	if c.Capacity != 3 {
		t.Fatalf("capacity = %d, want 3", c.Capacity)
	}
	sim := Entry{Kind: "xcodebuild"}
	if c.Admissible([]Entry{sim}, "xctest") {
		t.Fatal("two simulator jobs must not run together")
	}
	if !c.Admissible([]Entry{sim}, "godot") || !c.Admissible([]Entry{sim}, "gradle") {
		t.Fatal("game tests and gradle builds must run beside a simulator job")
	}
	if !c.Admissible([]Entry{sim}, "emulator") || c.Admissible([]Entry{sim, {Kind: "android-emulator"}}, "emulator") {
		t.Fatal("exactly one emulator must run beside a simulator job")
	}
	if c.Admissible([]Entry{{Kind: "godot"}, {Kind: "godot"}, {Kind: "gradle"}}, "remotion") {
		t.Fatal("the total capacity must hold")
	}
}

func TestParseConfigOverridesAndKeepsDefaults(t *testing.T) {
	c, err := ParseConfig(strings.NewReader(`# policy
capacity 2
limit simulator 2 xcodebuild   # replaces the default simulator group
limit gpu 1 godot remotion
warn 30m
warn gradle 10m
warn godot off
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Capacity != 2 || len(c.Limits) != 3 {
		t.Fatalf("got %+v", c)
	}
	if c.Limits[0].Max != 2 || len(c.Limits[0].Kinds) != 1 {
		t.Fatalf("simulator group not replaced: %+v", c.Limits[0])
	}
	if c.Limits[1].Name != "emulator" {
		t.Fatalf("default emulator group lost: %+v", c.Limits)
	}
	if c.WarnFor("xcodebuild") != 30*time.Minute || c.WarnFor("gradle") != 10*time.Minute || c.WarnFor("godot") != 0 {
		t.Fatalf("warn ages wrong: %+v", c)
	}
}

func TestParseConfigReportsMalformedLines(t *testing.T) {
	for in, want := range map[string]string{
		"capacity zero\n":            "line 1",
		"capacity 0\n":               "at least 1",
		"limit sim 1\n":              "limit needs",
		"limit sim 0 xcodebuild\n":   "at least 1",
		"\n\nwarn soon\n":            "line 3",
		"warn godot 10x\n":           "warn duration",
		"capaicty 3\n":               "unknown directive",
		"capacity 3 4\n":             "one number",
		"limit sim one xcodebuild\n": "at least 1",
	} {
		_, err := ParseConfig(strings.NewReader(in))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q: err = %v, want %q", in, err, want)
		}
	}
}

func TestLoadConfigAbsentUsesDefaultsAndMalformedNamesFile(t *testing.T) {
	dir := t.TempDir()
	c, err := LoadConfig(filepath.Join(dir, "heavy-slot"))
	if err != nil || c.Capacity != 3 {
		t.Fatalf("absent file: %+v %v", c, err)
	}
	p := filepath.Join(dir, "heavy-slot")
	if err := os.WriteFile(p, []byte("capacity many\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(p); err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("malformed file must be reported with its path, got %v", err)
	}
}
