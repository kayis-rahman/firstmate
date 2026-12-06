package hygiene

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestWorkspacePath(t *testing.T) {
	plist := "<dict><key>LastAccessedDate</key><date>x</date><key>WorkspacePath</key>\n\t<string>/a/B &amp; C/W.xcodeproj</string></dict>"
	if got := WorkspacePath(plist); got != "/a/B & C/W.xcodeproj" {
		t.Errorf("got %q", got)
	}
	if WorkspacePath("<dict></dict>") != "" {
		t.Error("no key must read as empty")
	}
}

func TestRunCopyID(t *testing.T) {
	wt := "/h/.no-mistakes/worktrees"
	for p, want := range map[string]string{
		wt + "/repo1/RUN9/Wool.xcodeproj": "RUN9",
		wt + "/repo1/RUN9":                "RUN9",
		wt + "/repo1":                     "",
		"/h/projects/wool/Wool.xcodeproj": "",
		wt + "-other/r/x":                 "",
	} {
		if got := RunCopyID(wt, p); got != want {
			t.Errorf("%s: got %q want %q", p, got, want)
		}
	}
	if RunCopyID("", "/x/y/z") != "" {
		t.Error("no worktrees folder means no run copy")
	}
}

func TestDerivedDataVerdict(t *testing.T) {
	for name, tc := range map[string]struct {
		ws            string
		exists, copy  bool
		runWhy, stays string
	}{
		"no workspace recorded": {"", false, false, "", ""},
		"workspace gone":        {"/w", false, false, "", ""},
		"project still there":   {"/w", true, false, "", "its workspace still exists"},
		"run copy, run ended":   {"/nm/w", true, true, "", ""},
		"run copy, run live":    {"/nm/w", true, true, "run is running", "its no-mistakes run is still going: run is running"},
		"run copy, gone":        {"/nm/w", false, true, "", ""},
	} {
		if got := DerivedDataVerdict(tc.ws, tc.exists, tc.copy, tc.runWhy); got != tc.stays {
			t.Errorf("%s: got %q want %q", name, got, tc.stays)
		}
	}
}

func TestBuildFolderKind(t *testing.T) {
	root := t.TempDir()
	mk := func(name string, files ...string) string {
		dir := filepath.Join(root, name)
		_ = os.MkdirAll(dir, 0o755)
		for _, f := range files {
			put(t, filepath.Join(dir, f), "x")
		}
		return dir
	}
	put(t, filepath.Join(root, "cargo", "CACHEDIR.TAG"), "Signature: 8a477f597d28d172789f06886806bc55\n")
	_ = os.MkdirAll(filepath.Join(root, "cargo", "debug"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "xc", "Build", "Products"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "gr", "build", "outputs"), 0o755)
	for dir, want := range map[string]string{
		filepath.Join(root, "xc"):              "xcode",
		filepath.Join(root, "gr"):              "gradle",
		filepath.Join(root, "cargo"):           "cargo",
		mk("rust2", ".rustc_info.json"):        "cargo",
		mk("puppeteer_dev_chrome_profile-AbC"): "puppeteer profile",
		mk("tagonly", "CACHEDIR.TAG"):          "",
		mk("notes", "a.txt"):                   "",
		mk("Index.noindex-not", "x"):           "",
	} {
		if got := BuildFolderKind(dir); got != want {
			t.Errorf("%s: got %q want %q", filepath.Base(dir), got, want)
		}
	}
}

func TestTmpBuildVerdict(t *testing.T) {
	now := time.Now()
	old, fresh := now.Add(-24*time.Hour), now.Add(-5*time.Minute)
	dir := "/tmp/wool-dd"
	idle := 120 * time.Minute
	for name, tc := range map[string]struct {
		mounts []string
		live   string
		last   time.Time
		stays  string
	}{
		"idle and unused":    {nil, "bash x", old, ""},
		"mounted on it":      {[]string{dir}, "", old, "a volume is mounted on it"},
		"mount inside it":    {[]string{dir + "/vol"}, "", old, "a volume is mounted on it"},
		"another mount":      {[]string{"/tmp/wool-dd2"}, "", old, ""},
		"a process names it": {nil, "xcodebuild -derivedDataPath /tmp/wool-dd/x", old, "live session (a process uses it)"},
		"changed recently":   {nil, "", fresh, "changed within 120 min"},
	} {
		if got := TmpBuildVerdict(dir, tc.mounts, tc.live, tc.last, idle, now); got != tc.stays {
			t.Errorf("%s: got %q want %q", name, got, tc.stays)
		}
	}
}

func TestParseHdiutil(t *testing.T) {
	out := "framework : 1\n================================================\nimage-path      : /Volumes/X Y/a.sparseimage\nimage-type : sparse\n/dev/disk7\tGUID_partition_scheme\t\n/dev/disk8s1\tApple_APFS\t/private/tmp/wool-vol\n================================================\nimage-path      : /x/b.dmg\n/dev/disk9s1\tApple_HFS\t/Volumes/b\n/dev/disk9s2\tApple_HFS\t/private/tmp/s/1/avdvol\n"
	want := []mountedImage{
		{"/Volumes/X Y/a.sparseimage", []string{"/private/tmp/wool-vol"}},
		{"/x/b.dmg", []string{"/Volumes/b", "/private/tmp/s/1/avdvol"}},
	}
	if got := ParseHdiutil(out); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestSettingsMacosKeys(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "hygiene")
	s, _ := LoadSettings(f, d, "")
	if s.DerivedDataDir != d+"/Library/Developer/Xcode/DerivedData" || s.WorktreesDir != d+"/.no-mistakes/worktrees" || s.TmpRoot != "" {
		t.Fatalf("defaults: %+v", s)
	}
	put(t, f, "tmp-root /t\nderived-data-dir ~/dd\nno-mistakes-worktrees-dir /w\n")
	s, err := LoadSettings(f, d, "")
	if err != nil || s.TmpRoot != "/t" || s.DerivedDataDir != d+"/dd" || s.WorktreesDir != "/w" {
		t.Fatalf("%+v %v", s, err)
	}
}
