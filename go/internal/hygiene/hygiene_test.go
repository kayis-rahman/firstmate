package hygiene

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseThresholds(t *testing.T) {
	f := filepath.Join(t.TempDir(), "disk-thresholds")
	put(t, f, "# c\ninternal / 15\nexternal /Volumes/Mac Extd 5\nexternal \"/Volumes/A B\" 6\n/x 7\ninternal-threshold-gb 9\nexternal /nogb\n")
	want := []Threshold{{"/", 15}, {"/Volumes/Mac Extd", 5}, {"/Volumes/A B", 6}, {"/x", 7}, {"/", 9}}
	if got := ParseThresholds(f, 15); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if got := ParseThresholds(f+".absent", 15); len(got) != 2 || got[0].GB != 15 || got[1].Mount != "/Volumes/Mac Extended" {
		t.Fatalf("defaults: %v", got)
	}
	// The internal default is the caller's alarm, not a constant.
	if got := ParseThresholds(f+".absent", 25); got[0] != (Threshold{"/", 25}) {
		t.Fatalf("derived default: %v", got)
	}
	put(t, f, "internal auto\nexternal /Volumes/X 4\n")
	if got := ParseThresholds(f, 25); !reflect.DeepEqual(got, []Threshold{{"/", 25}, {"/Volumes/X", 4}}) {
		t.Fatalf("auto: %v", got)
	}
	put(t, f, "internal / 7\n")
	if got := ParseThresholds(f, 25); !reflect.DeepEqual(got, []Threshold{{"/", 7}}) {
		t.Fatalf("explicit wins: %v", got)
	}
	put(t, f, "external /Volumes/X 4\n")
	if got := ParseThresholds(f, 25); !reflect.DeepEqual(got, []Threshold{{"/Volumes/X", 4}}) {
		t.Fatalf("external only: %v", got)
	}
}

func TestScratchVerdict(t *testing.T) {
	now := time.Now()
	old, fresh := now.Add(-24*time.Hour), now.Add(-5*time.Minute)
	dir := "/tmp/claude-1/s/111"
	live := "bash /tmp/claude-1/s/222/run.sh\nn/tmp/claude-1/s/333/scratchpad\n"
	for name, tc := range map[string]struct {
		live  string
		last  time.Time
		from  string
		stays string
	}{
		"dead and idle":      {live, old, "", ""},
		"process names it":   {live + "sleep /tmp/claude-1/s/111/x", old, "", "live session (a process uses it)"},
		"cwd names it":       {live + "\nn/tmp/claude-1/s/111/scratchpad", old, "", "live session (a process uses it)"},
		"changed recently":   {live, fresh, "", "changed within 120 min"},
		"sweep runs from it": {live, old, dir + "/scratchpad", "running from it"},
		"another session":    {live, old, "/tmp/claude-1/s/222", ""},
	} {
		if got := ScratchVerdict(dir, tc.live, tc.last, 120*time.Minute, now, tc.from); got != tc.stays {
			t.Errorf("%s: got %q want %q", name, got, tc.stays)
		}
	}
}

func TestSettings(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "hygiene")
	s, err := LoadSettings(f, d, "")
	if err != nil || s.EvidenceMaxAge != 2 || s.ArchiveDir != "/Volumes/Mac Extd/firstmate-archive" {
		t.Fatalf("defaults: %+v %v", s, err)
	}
	if s.ScratchIdleMin != 120 || s.ScratchRoot != "" {
		t.Fatalf("scratch defaults: %+v", s)
	}
	put(t, f, "runner-work-root /Volumes/Mac Extd/work\narchive-dir ~/a\nevidence-max-age-days 5\nscratch-root /tmp/s\nscratch-idle-minutes 30\n")
	s, err = LoadSettings(f, d, "")
	if err != nil || !reflect.DeepEqual(s.RunnerRoots, []string{"/Volumes/Mac Extd/work"}) || s.ArchiveDir != d+"/a" || s.EvidenceMaxAge != 5 ||
		s.ScratchRoot != "/tmp/s" || s.ScratchIdleMin != 30 {
		t.Fatalf("%+v %v", s, err)
	}
	for _, bad := range []string{"archive-dir relative", "typo /x", "evidence-max-age-days x", "scratch-idle-minutes -1", "scratch-root rel"} {
		put(t, f, bad+"\n")
		if _, err := LoadSettings(f, d, ""); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestKeepList(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "keep")
	put(t, f, "# keep\n/Volumes/Mac Extd/PS5\n~/research\n")
	k, err := LoadKeepList(f, "/h")
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string][2]bool{
		"/Volumes/Mac Extd/PS5":                   {true, true},
		"/volumes/mac extd/ps5/clip":              {true, true},
		"/Volumes/Mac Extd/PS5-other":             {false, false},
		"/Volumes/Mac Extd":                       {false, true},
		"/h/research/a":                           {true, true},
		"/h/Library/Developer/CoreSimulator/Devs": {true, true},
		"/h/elsewhere":                            {false, false},
	} {
		if got := [2]bool{k.Covers(p), k.Blocks(p)}; got != want {
			t.Errorf("%s: covers,blocks=%v want %v", p, got, want)
		}
	}
}

func TestTaskClassification(t *testing.T) {
	home := t.TempDir()
	data, state := home+"/data", home+"/state"
	put(t, data+"/backlog.md", "## In flight\n- [ ] flying - x\n- bare - x\n## Queued\n- [ ] queued - x blocked-by: flying\n- [ ] held - x (hold: y)\n## Done\n- [x] done1 - x\n- [x] reopened - x\n- [ ] reopened - x\n- [x] metad - x\n")
	put(t, data+"/done-archive.md", "## Archived\n- [x] old - x\n")
	put(t, data+"/secondmates.md", "- mate - persistent\n")
	put(t, data+"/gone/report.md", "r")
	put(t, data+"/mate/brief.md", "b")
	put(t, data+"/notes/a.txt", "n")
	put(t, state+"/metad.meta", "worktree=/x\n")
	tasks := LoadTasks(home, data, state, "")
	for id, finished := range map[string]bool{
		"done1": true, "old": true, "gone": true,
		"flying": false, "bare": false, "queued": false, "held": false,
		"reopened": false, "metad": false, "mate": false, "notes": false,
	} {
		if got := tasks.Unfinished(id) == ""; got != finished {
			t.Errorf("%s: finished=%v (%q)", id, got, tasks.Unfinished(id))
		}
	}
	put(t, home+"/.tasks.toml", "backend = \"beads\"\n")
	if LoadTasks(home, data, state, "").Unfinished("done1") == "" {
		t.Error("non-markdown backend must keep everything")
	}
	if LoadTasks(t.TempDir(), home+"/none", state, "").Unfinished("done1") == "" {
		t.Error("missing backlog must keep everything")
	}
}

func TestToolOutputClassification(t *testing.T) {
	line := func(head, tag string) string { return head + "\n  4     [" + tag + "]  1 B  /p/4/r\n" }
	for tag, want := range map[string]string{"leased": "leased", "in-use": "in-use", "unmerged": "unmerged", "dirty": "dirty", "disposable": ""} {
		head := "Dry run: nothing disposable"
		if tag == "disposable" {
			head = "Dry run: would destroy 1 worktree in /p"
		}
		if got := ClassifyPreview(line(head, tag)); got != want {
			t.Errorf("%s: %q", tag, got)
		}
	}
	if ClassifyPreview("") != "unverified" {
		t.Error("unknown output must keep the slot")
	}
	run := func(status string) string { return "run:\n  id: \"A\"\n  branch: b\n  status: " + status + "\n" }
	for status, finished := range map[string]bool{"completed": true, "failed": true, "cancelled": true, "running": false, "pending": false, "ci_monitor_interrupted": false} {
		if (RunFinished(run(status), "A") == "") != finished {
			t.Errorf("run %s", status)
		}
	}
	if RunFinished(run("completed"), "B") == "" {
		t.Error("another run's status must not count")
	}
	for name, want := range map[string]bool{"build": true, "simbuild-2": true, "DerivedData": true, "builder": false, "sim-evidence": false} {
		if BuildOutput(name) != want {
			t.Errorf("build output %s", name)
		}
	}
}

func TestPackVerifyRemove(t *testing.T) {
	d := t.TempDir()
	src := d + "/task"
	put(t, src+"/report.md", "keep me")
	put(t, src+"/sub/notes.md", "packed")
	put(t, src+"/sub/shot.png", "png")
	put(t, src+"/ro/f", "x")
	put(t, src+"/clip.MP4", "video")
	put(t, src+"/kept/f", "k")
	if err := os.Symlink("sub/shot.png", src+"/link"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(src+"/ro", 0o555); err != nil {
		t.Fatal(err)
	}
	plan, vids, err := packPlan(src, KeepList{src + "/kept"})
	if err != nil || !reflect.DeepEqual(vids, []string{"clip.MP4"}) {
		t.Fatal(vids, err)
	}
	var names []string
	for _, e := range plan {
		names = append(names, e.rel)
	}
	if got := strings.Join(names, " "); got != "link ro ro/f sub sub/notes.md sub/shot.png" {
		t.Fatal(got)
	}
	tarPath := d + "/t.tar"
	if err := writeTar(tarPath, src, plan); err != nil {
		t.Fatal(err)
	}
	if err := verifyTar(tarPath, plan); err != nil {
		t.Fatal(err)
	}
	short := d + "/short.tar"
	if err := writeTar(short, src, plan[:2]); err != nil {
		t.Fatal(err)
	}
	if verifyTar(short, plan) == nil {
		t.Fatal("a tar missing entries verified")
	}
	if _, left := removePacked(src, plan); left != 0 {
		t.Fatal("left", left)
	}
	for p, want := range map[string]bool{"report.md": true, "clip.MP4": true, "kept/f": true, "sub": false, "ro": false, "link": false} {
		if exists(src+"/"+p) != want {
			t.Errorf("%s exists=%v", p, !want)
		}
	}
}

func TestRemoveTreeMovesVideos(t *testing.T) {
	d := t.TempDir()
	put(t, d+"/c/mod/clip.mov", "v")
	put(t, d+"/c/mod/go.mod", "m")
	if err := os.Chmod(d+"/c/mod", 0o755); err != nil {
		t.Fatal(err)
	}
	if removeTree(d+"/c", d+"/missing/archive", d+"/missing/archive/videos") == nil || !exists(d+"/c/mod/clip.mov") {
		t.Fatal("a tree with video must stay when there is no archive")
	}
	if err := removeTree(d+"/c", d+"/archive", d+"/archive/videos"); err != nil {
		t.Fatal(err)
	}
	if exists(d+"/c") || !exists(d+"/archive/videos/mod/clip.mov") {
		t.Fatal("video not moved or tree left")
	}
}

func TestArchiveOnUnmountedVolume(t *testing.T) {
	if archiveReady("/Volumes/fm-hygiene-no-such-volume/archive") == nil {
		t.Fatal("unmounted volume accepted")
	}
}
