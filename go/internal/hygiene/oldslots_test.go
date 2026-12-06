package hygiene

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// oldSlotFixture builds a pool with one slot: a clone whose branch has an
// unpushed commit, a modified file, an untracked file and an untracked video,
// every file aged days days. A fake treehouse reports it unmerged and removes it
// only for destroy --yes --include-unlanded.
func oldSlotFixture(t *testing.T, days int) (*env, *bytes.Buffer, string) {
	t.Helper()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	gitIn(t, root, "init", "-q", "--bare", "-b", "main", remote)
	slotDir := filepath.Join(root, "pool", "p1", "1", "proj")
	gitIn(t, root, "clone", "-q", remote, slotDir)
	put(t, filepath.Join(slotDir, "a.txt"), "one\n")
	gitIn(t, slotDir, "add", ".")
	gitIn(t, slotDir, "commit", "-q", "-m", "base")
	gitIn(t, slotDir, "push", "-q", "origin", "HEAD:main")
	put(t, filepath.Join(slotDir, "b.txt"), "unpushed\n")
	gitIn(t, slotDir, "add", ".")
	gitIn(t, slotDir, "commit", "-q", "-m", "unpushed")
	put(t, filepath.Join(slotDir, "a.txt"), "edited\n")
	put(t, filepath.Join(slotDir, "sub", "new.txt"), "untracked\n")
	put(t, filepath.Join(slotDir, "clip.mp4"), "video")
	put(t, filepath.Join(root, "pool", "p1", "treehouse-state.json"), `{"worktrees":[{"name":"1","path":"`+slotDir+`"}]}`)

	bin := filepath.Join(root, "bin")
	put(t, filepath.Join(bin, "treehouse"), "#!/bin/sh\n"+
		"path=$2; yes=0; inc=0\n"+
		"for a in \"$@\"; do [ \"$a\" = --yes ] && yes=1; [ \"$a\" = --include-unlanded ] && inc=1; done\n"+
		"if [ $yes = 0 ]; then echo '  1     [unmerged]  '$path'  re-run'; exit 0; fi\n"+
		"[ $inc = 1 ] || exit 1\nrm -rf \"$path\"\n")
	if err := os.Chmod(filepath.Join(bin, "treehouse"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	filepath.WalkDir(slotDir, func(p string, d os.DirEntry, _ error) error {
		if !strings.Contains(p, "/.git") {
			age(t, p, days)
		}
		return nil
	})
	gitDir := filepath.Join(slotDir, ".git")
	for _, f := range []string{"HEAD", "index", "logs/HEAD"} {
		age(t, filepath.Join(gitDir, f), days)
	}
	var out bytes.Buffer
	e := &env{
		out: &out, state: filepath.Join(root, "state"), treehouseRoot: filepath.Join(root, "pool"), yes: true,
		oldDays: 3, cwds: []string{}, floorBytes: 1,
		settings: Settings{ArchiveDir: filepath.Join(root, "archive")},
	}
	return e, &out, slotDir
}

func TestOldSlotArchivedThenRemoved(t *testing.T) {
	e, out, slotDir := oldSlotFixture(t, 9)
	e.yes = false
	e.sweepSlots()
	if got := out.String(); !strings.Contains(got, "would remove slot") || !strings.Contains(got, "unmerged, idle 9d; archived first") || !exists(slotDir) {
		t.Fatalf("dry run:\n%s", got)
	}
	if exists(e.settings.ArchiveDir) {
		t.Fatal("dry run wrote to the archive")
	}
	out.Reset()
	e.yes = true
	e.sweepSlots()
	got := out.String()
	if !strings.Contains(got, "archived slot pool=p1 slot=1 branch=main -> ") || !strings.Contains(got, "removed slot") || exists(slotDir) {
		t.Fatalf("sweep:\n%s", got)
	}
	dirs, _ := filepath.Glob(filepath.Join(e.settings.ArchiveDir, "treehouse-slots", "p1", "1-*"))
	if len(dirs) != 1 || strings.HasSuffix(dirs[0], ".partial") {
		t.Fatalf("archive folders: %v", dirs)
	}
	// The unpushed commit survives in a bundle that verifies against a fresh clone.
	probe := t.TempDir()
	gitIn(t, probe, "init", "-q")
	if o := gitIn(t, probe, "bundle", "list-heads", filepath.Join(dirs[0], "unlanded.bundle")); !strings.Contains(o, "refs/heads/main") {
		t.Fatalf("bundle heads: %s", o)
	}
	// The tar holds the edited tracked file and the untracked file, not the video.
	f, err := os.Open(filepath.Join(dirs[0], "uncommitted.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, _ := gzip.NewReader(f)
	tr := tar.NewReader(gz)
	have := map[string]string{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		b, _ := io.ReadAll(tr)
		have[h.Name] = string(b)
	}
	if len(have) != 2 || have["a.txt"] != "edited\n" || have["sub/new.txt"] != "untracked\n" {
		t.Fatalf("tar: %v", have)
	}
	// The video moved to the video archive before the slot went.
	if vids, _ := filepath.Glob(filepath.Join(e.settings.ArchiveDir, "videos", "treehouse", "p1", "1", "clip*.mp4")); len(vids) != 1 {
		t.Fatalf("video not archived: %v", vids)
	}
	if m, _ := os.ReadFile(filepath.Join(dirs[0], "manifest.txt")); !strings.Contains(string(m), "branch=main") || !strings.Contains(string(m), "files=2") {
		t.Fatalf("manifest: %s", m)
	}
}

func TestOldSlotStays(t *testing.T) {
	for name, tc := range map[string]struct {
		days  int
		tweak func(e *env, slot string)
		why   string
	}{
		"too recent":      {1, nil, "changed 24h ago, under 3d"},
		"switched off":    {9, func(e *env, _ string) { e.oldDays = 0 }, "old-slot cleanup is off"},
		"process in it":   {9, func(e *env, s string) { e.cwds = []string{s + "/sub"} }, "a process runs in it"},
		"leased":          {9, nil, "leased"},
		"archive missing": {9, func(e *env, _ string) { e.settings.ArchiveDir = "/Volumes/no-such-volume-xyz/a" }, "is not mounted"},
		"breaches floor":  {9, func(e *env, _ string) { e.floorBytes = 1 << 62 }, "would drop below"},
	} {
		e, out, slotDir := oldSlotFixture(t, tc.days)
		if tc.tweak != nil {
			tc.tweak(e, slotDir)
		}
		if tc.why == "leased" {
			// A leased slot is classified by the pool state, not by age.
			put(t, filepath.Join(e.treehouseRoot, "p1", "treehouse-state.json"), `{"worktrees":[{"name":"1","path":"`+slotDir+`","leased":true,"lease_holder":"x"}]}`)
		}
		e.sweepSlots()
		if got := out.String(); !strings.Contains(got, "skip slot") || !strings.Contains(got, tc.why) || !exists(slotDir) {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

func TestOldSlotBrokenArchiveKeepsSlot(t *testing.T) {
	e, out, slotDir := oldSlotFixture(t, 9)
	// A file where the archive's treehouse-slots folder must go makes the write fail.
	put(t, filepath.Join(e.settings.ArchiveDir, "treehouse-slots"), "in the way")
	e.sweepSlots()
	if got := out.String(); !strings.Contains(got, "could not archive its unlanded work") || !exists(slotDir) {
		t.Fatalf("\n%s", got)
	}
}

func TestVerifySlotTarCatchesMismatch(t *testing.T) {
	d := t.TempDir()
	put(t, filepath.Join(d, "x.txt"), "one")
	tp := filepath.Join(t.TempDir(), "x.tar.gz")
	if err := writeSlotTar(tp, d, []string{"x.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := verifySlotTar(tp, d, []string{"x.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := verifySlotTar(tp, d, []string{"x.txt", "y.txt"}); err == nil {
		t.Fatal("a missing file went unnoticed")
	}
	put(t, filepath.Join(d, "x.txt"), "two")
	if err := verifySlotTar(tp, d, []string{"x.txt"}); err == nil {
		t.Fatal("changed content went unnoticed")
	}
}
