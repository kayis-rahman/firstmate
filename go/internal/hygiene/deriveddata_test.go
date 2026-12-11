package hygiene

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseWorkspacePath(t *testing.T) {
	plist := "<?xml version=\"1.0\"?><plist><dict>\n\t<key>LastAccessedDate</key>\n\t<date>2026-12-01T00:00:00Z</date>\n\t<key>WorkspacePath</key>\n\t<string>/Volumes/Mac Extd/W &amp; Co/Wool.xcodeproj</string>\n</dict></plist>"
	if got := ParseWorkspacePath(plist); got != "/Volumes/Mac Extd/W & Co/Wool.xcodeproj" {
		t.Errorf("got %q", got)
	}
	if ParseWorkspacePath("<plist></plist>") != "" {
		t.Error("a plist with no WorkspacePath must give nothing")
	}
}

func TestXcodeUseOf(t *testing.T) {
	build := func(pid int, cmd string) psProc { return psProc{pid: pid, ppid: 1, cmd: cmd} }
	for name, tc := range map[string]struct {
		procs    []psProc
		cwds     map[int]string
		live     string
		building bool
		loose    bool
		uses     map[string]bool // workspace -> in use
	}{
		"nothing runs": {nil, nil, "bash x", false, false, map[string]bool{"/p/W.xcodeproj": false}},
		"named project": {[]psProc{build(1, "/usr/bin/xcodebuild -project /p/W.xcodeproj -scheme S")}, nil, "", true, false,
			map[string]bool{"/p/W.xcodeproj": true, "/p/Other.xcodeproj": false}},
		"named workspace with spaces": {[]psProc{build(1, "xcodebuild -workspace /Volumes/Mac Extd/W.xcworkspace -scheme S")}, nil, "", true, false,
			map[string]bool{"/Volumes/Mac Extd/W.xcworkspace": true, "/p/W.xcodeproj": false}},
		"no project, folder known": {[]psProc{build(7, "xcodebuild test -scheme S")}, map[int]string{7: "/p"}, "", true, false,
			map[string]bool{"/p/W.xcodeproj": true, "/q/X.xcodeproj": false}},
		"relative project uses its folder": {[]psProc{build(7, "xcodebuild -project W.xcodeproj")}, map[int]string{7: "/p"}, "", true, false,
			map[string]bool{"/p/W.xcodeproj": true, "/q/X.xcodeproj": false}},
		"no project, folder unknown": {[]psProc{build(7, "xcodebuild test")}, nil, "", true, true, nil},
		"runner without xcodebuild":  {[]psProc{build(9, "/x/WoolUITests-Runner.app/WoolUITests-Runner")}, nil, "", true, true, nil},
		"runner driven by xcodebuild": {[]psProc{build(9, "/x/WoolUITests-Runner.app/WoolUITests-Runner"), build(1, "xcodebuild -project /p/W.xcodeproj")}, nil, "", true, false,
			map[string]bool{"/p/W.xcodeproj": true, "/q/X.xcodeproj": false}},
		"agent that only mentions it": {[]psProc{build(3, "claude --prompt run xcodebuild -project /p/W.xcodeproj")}, nil, "", false, false,
			map[string]bool{"/p/W.xcodeproj": false}},
		"table unreadable, text says build": {nil, nil, "/usr/bin/xcodebuild -scheme X", true, true, nil},
	} {
		u := xcodeUseOf(tc.procs, tc.cwds, tc.live)
		if u.building != tc.building || (u.loose != "") != tc.loose {
			t.Errorf("%s: building=%v loose=%q", name, u.building, u.loose)
		}
		for ws, want := range tc.uses {
			if got := u.uses(ws) != ""; got != want {
				t.Errorf("%s: uses(%s)=%v", name, ws, got)
			}
		}
	}
}

func TestDerivedDataVerdict(t *testing.T) {
	now := time.Now()
	old, fresh := now.Add(-24*time.Hour), now.Add(-5*time.Minute)
	idle := 120 * time.Minute
	dd := "/dd/Wool-abc"
	none := xcodeUse{}
	building := xcodeUse{building: true, named: []string{"/p/Other.xcodeproj"}}
	onWool := xcodeUse{building: true, named: []string{"/p/Wool.xcodeproj"}}
	loose := xcodeUse{building: true, loose: "a running xcodebuild names no project this sweep can find"}
	for name, tc := range map[string]struct {
		path, ws string
		u        xcodeUse
		live     string
		last     time.Time
		stays    string
	}{
		"stale, nothing runs":           {dd, "/p/Wool.xcodeproj", none, "bash", old, ""},
		"stale, another project builds": {dd, "/p/Wool.xcodeproj", building, "bash", old, ""},
		"its project is building":       {dd, "/p/Wool.xcodeproj", onWool, "bash", old, "a running xcodebuild is building /p/Wool.xcodeproj"},
		"changed recently":              {dd, "/p/Wool.xcodeproj", none, "bash", fresh, "changed within 120 min"},
		"a process names it":            {dd, "/p/Wool.xcodeproj", none, "swift-frontend -o /dd/Wool-abc/o", old, "a process uses it"},
		"another folder is named":       {dd, "/p/Wool.xcodeproj", none, "swift-frontend -o /dd/Wool-abcdef/o", old, ""},
		"unmatchable build":             {dd, "/p/Wool.xcodeproj", loose, "bash", old, loose.loose},
		"shared cache, build running":   {"/dd/ModuleCache.noindex", "", building, "bash", old, "an Xcode build is running"},
		"shared cache, idle":            {"/dd/ModuleCache.noindex", "", none, "bash", old, ""},
		"no plist, build running":       {"/dd/odd", "", onWool, "bash", old, "an Xcode build is running"},
	} {
		if got := DerivedDataVerdict(tc.path, tc.ws, tc.u, tc.live, tc.last, idle, now); got != tc.stays {
			t.Errorf("%s: got %q want %q", name, got, tc.stays)
		}
	}
}

// ddFixture lays out a DerivedData folder with two project folders, a shared
// cache, and a loose file, all old, and returns it with the project paths.
func ddFixture(t *testing.T, e *env) (dd string) {
	t.Helper()
	dd = filepath.Join(e.userHome, "Library", "Developer", "Xcode", "DerivedData")
	e.settings.DerivedDataDir = dd
	for name, ws := range map[string]string{"Wool-aaaa": "/proj/Wool.xcodeproj", "Pets-bbbb": "/proj/Pets.xcodeproj"} {
		put(t, filepath.Join(dd, name, "info.plist"), "<plist><dict><key>WorkspacePath</key><string>"+ws+"</string></dict></plist>")
		put(t, filepath.Join(dd, name, "Build", "o"), "x")
	}
	put(t, filepath.Join(dd, "ModuleCache.noindex", "m"), "x")
	put(t, filepath.Join(dd, "info.txt"), "x")
	filepath.WalkDir(dd, func(p string, _ os.DirEntry, _ error) error { age(t, p, 10); return nil })
	return dd
}

func TestSweepDerivedDataPerProject(t *testing.T) {
	// Wool is being built, Pets is not: only Pets goes. The shared cache stays while a build runs.
	fakeTools(t, "  50     1    10:00   0:05.00 /usr/bin/xcodebuild -project /proj/Wool.xcodeproj -scheme S\n", "", "/usr/bin/xcodebuild -project /proj/Wool.xcodeproj -scheme S\n", "")
	e, out := testEnv(t, true)
	dd := ddFixture(t, e)
	e.sweepDerivedData()
	s := out.String()
	for _, want := range []string{
		"skip derived data " + dd + "/Wool-aaaa: a running xcodebuild is building /proj/Wool.xcodeproj",
		"removed derived data " + dd + "/Pets-bbbb size=",
		"skip derived data " + dd + "/ModuleCache.noindex: an Xcode build is running",
		"skip derived data " + dd + "/info.txt: an Xcode build is running",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if !exists(dd+"/Wool-aaaa") || exists(dd+"/Pets-bbbb") || !exists(dd+"/ModuleCache.noindex") || !exists(dd) {
		t.Errorf("wrong folders left:\n%s", s)
	}
}

func TestSweepDerivedDataNoBuildClearsAllOld(t *testing.T) {
	fakeTools(t, "", "", "bash\n", "")
	e, out := testEnv(t, false)
	dd := ddFixture(t, e)
	// A recent folder stays whatever else is true; a booted simulator alone is no reason to keep any.
	put(t, filepath.Join(dd, "Fresh-cccc", "info.plist"), "<plist><dict><key>WorkspacePath</key><string>/proj/Fresh.xcodeproj</string></dict></plist>")
	e.sweepDerivedData()
	s := out.String()
	for _, n := range []string{"Wool-aaaa", "Pets-bbbb", "ModuleCache.noindex", "info.txt"} {
		if !strings.Contains(s, "would remove derived data "+dd+"/"+n+" size=") {
			t.Errorf("%s not offered:\n%s", n, s)
		}
	}
	if !strings.Contains(s, "skip derived data "+dd+"/Fresh-cccc: changed within 120 min") {
		t.Errorf("recent folder not kept:\n%s", s)
	}
	for _, n := range []string{"Wool-aaaa", "Pets-bbbb", "Fresh-cccc"} {
		if !exists(dd + "/" + n) {
			t.Errorf("dry run removed %s", n)
		}
	}
}

func TestSweepDerivedDataLooseBuildKeepsProjects(t *testing.T) {
	// xcodebuild with no project and no readable folder: project folders stay, with the reason.
	fakeTools(t, "  50     1    10:00   0:05.00 /usr/bin/xcodebuild test -scheme S\n", "", "xcodebuild test\n", "")
	e, out := testEnv(t, true)
	dd := ddFixture(t, e)
	e.sweepDerivedData()
	if !exists(dd+"/Wool-aaaa") || !exists(dd+"/Pets-bbbb") {
		t.Fatalf("project folder removed:\n%s", out)
	}
	if !strings.Contains(out.String(), "skip derived data "+dd+"/Wool-aaaa: a running xcodebuild names no project this sweep can find") {
		t.Errorf("no reason:\n%s", out)
	}
}

func TestSweepDerivedDataDeepShortensWindow(t *testing.T) {
	fakeTools(t, "", "", "bash\n", "")
	e, out := testEnv(t, false)
	dd := ddFixture(t, e)
	put(t, filepath.Join(dd, "Recent-dddd", "info.plist"), "<plist><dict><key>WorkspacePath</key><string>/proj/R.xcodeproj</string></dict></plist>")
	ago := time.Now().Add(-90 * time.Minute)
	for _, p := range []string{dd + "/Recent-dddd/info.plist", dd + "/Recent-dddd"} {
		os.Chtimes(p, ago, ago)
	}
	e.sweepDerivedData()
	if !strings.Contains(out.String(), "skip derived data "+dd+"/Recent-dddd: changed within 120 min") {
		t.Fatalf("normal window:\n%s", out)
	}
	out.Reset()
	e.level = levelDeep
	e.sweepDerivedData()
	if !strings.Contains(out.String(), "would remove derived data "+dd+"/Recent-dddd size=") {
		t.Fatalf("deep window:\n%s", out)
	}
}

func TestSweepDerivedDataKeepListAndName(t *testing.T) {
	fakeTools(t, "", "", "bash\n", "")
	e, out := testEnv(t, true)
	dd := ddFixture(t, e)
	e.keep = KeepList{dd + "/Pets-bbbb"}
	e.sweepDerivedData()
	if !exists(dd+"/Pets-bbbb") || !strings.Contains(out.String(), "skip derived data "+dd+"/Pets-bbbb: kept by keep list") {
		t.Fatalf("kept folder removed:\n%s", out)
	}
	if exists(dd+"/Wool-aaaa") || !exists(dd) {
		t.Fatalf("stale folder kept or root removed:\n%s", out)
	}
	e2, out2 := testEnv(t, true)
	e2.settings.DerivedDataDir = filepath.Join(e2.userHome, "NotIt")
	put(t, filepath.Join(e2.settings.DerivedDataDir, "x"), "x")
	e2.sweepDerivedData()
	if !strings.Contains(out2.String(), "not a folder named DerivedData") || !exists(e2.settings.DerivedDataDir+"/x") {
		t.Fatalf("mistyped root swept:\n%s", out2)
	}
}
