package hygiene

import (
	"archive/tar"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func age(t *testing.T, p string, days int) {
	t.Helper()
	old := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestPRDone(t *testing.T) {
	for in, want := range map[string]bool{
		`[{"state":"MERGED"}]`:                    true,
		`[{"state":"CLOSED"},{"state":"MERGED"}]`: true,
		`[{"state":"MERGED"},{"state":"OPEN"}]`:   false,
		`[]`:                                      false,
		`not json`:                                false,
		`[{"state":"OPEN"}]`:                      false,
	} {
		if PRDone(in) != want {
			t.Errorf("PRDone(%s) = %v", in, !want)
		}
	}
}

func TestBranchVerdict(t *testing.T) {
	for name, tc := range map[string]struct {
		b                 string
		out, merged, gone bool
		act               string
	}{
		"default":     {"main", false, true, false, "keep"},
		"checked out": {"fm/x", true, true, false, "keep"},
		"merged":      {"fm/x", false, true, false, "delete"},
		"gone":        {"fm/x", false, false, true, "force"},
		"live":        {"fm/x", false, false, false, "keep"},
	} {
		if act, _ := BranchVerdict(tc.b, "main", tc.out, tc.merged, tc.gone); act != tc.act {
			t.Errorf("%s: %s", name, act)
		}
	}
}

func TestPruneRepoLocalBranches(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "proj")
	gitIn(t, root, "init", "-q", "-b", "main", repo)
	put(t, filepath.Join(repo, "a"), "1")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "one")
	gitIn(t, repo, "branch", "merged") // same commit as main: merged
	gitIn(t, repo, "branch", "inwt")   // merged but used by a worktree
	gitIn(t, repo, "worktree", "add", "-q", filepath.Join(root, "wt"), "inwt")
	gitIn(t, repo, "checkout", "-q", "-b", "unmerged")
	put(t, filepath.Join(repo, "b"), "2")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "two")
	gitIn(t, repo, "checkout", "-q", "-b", "current-unmerged-sibling", "main")

	var out bytes.Buffer
	e := &env{out: &out, projects: root}
	e.sweepBranches()
	if got := out.String(); !strings.Contains(got, "would delete branch proj:merged") || strings.Contains(got, "inwt") || strings.Contains(got, "unmerged]") || !strings.Contains(got, "skip remote branches") {
		t.Fatalf("dry run:\n%s", got)
	}
	if !strings.Contains(gitIn(t, repo, "branch", "--list", "merged"), "merged") {
		t.Fatal("dry run deleted a branch")
	}
	out.Reset()
	e.yes = true
	e.sweepBranches()
	have := gitIn(t, repo, "branch", "--format=%(refname:short)")
	for _, keep := range []string{"main", "inwt", "unmerged", "current-unmerged-sibling"} {
		if !strings.Contains(have, keep) {
			t.Errorf("%s was deleted: %s", keep, have)
		}
	}
	if strings.Contains(have, "merged\n") && !strings.Contains(have, "unmerged") {
		t.Errorf("merged survived: %s", have)
	}
	for _, l := range strings.Fields(have) {
		if l == "merged" {
			t.Errorf("merged survived: %s", have)
		}
	}
}

func TestParseLavish(t *testing.T) {
	out := `sessions[3]{file,status,url,pending_prompts,listener}:
  /tmp/a b/index.html,open,"http://192.168.0.87:4387/session/4d6b",0,none
  /tmp/c,d/index.html,feedback,"http://h:1/session/ff",2,none
  /tmp/x.html,ended,"http://h:1/session/ee",0,none
help[1]: Run something
`
	got := ParseLavish(out)
	if len(got) != 3 || got[0].file != "/tmp/a b/index.html" || got[0].key != "4d6b" || got[0].base != "http://192.168.0.87:4387" ||
		got[1].file != "/tmp/c,d/index.html" || got[1].status != "feedback" || got[2].status != "ended" {
		t.Fatalf("%+v", got)
	}
}

func TestEndLavishUsesLocalServer(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { path = r.URL.Path }))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	s := lavishSession{key: "ab12", base: "http://lavish-host-gone.invalid:" + port}
	if err := endLavish(s); err != nil || path != "/api/ab12/end" {
		t.Fatalf("err=%v path=%q", err, path)
	}
	down := lavishSession{key: "ab12", base: "http://lavish-host-gone.invalid:1"}
	if err := endLavish(down); err == nil {
		t.Fatal("no server anywhere must stay a skip")
	}
}

func TestLogAge(t *testing.T) {
	d := t.TempDir()
	put(t, filepath.Join(d, "run1", "log.txt"), "x")
	if err := os.MkdirAll(filepath.Join(d, "run2"), 0o755); err != nil {
		t.Fatal(err)
	}
	age(t, filepath.Join(d, "run1", "log.txt"), 9)
	if got := logAge(filepath.Join(d, "run1"), "run1"); time.Since(got) < 8*24*time.Hour {
		t.Fatalf("file age %v", got)
	}
	if !logAge(filepath.Join(d, "run2"), "run2").IsZero() {
		t.Fatal("an empty run folder has no age")
	}
}

func TestRunnerLeftovers(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "actions-runner-a", "_work")
	diag := filepath.Join(root, "actions-runner-a", "_diag")
	put(t, filepath.Join(work, "_temp", "x"), "x")
	put(t, filepath.Join(work, "_tool", "go", "y"), "y")
	put(t, filepath.Join(work, "repo", "keep.txt"), "src")
	put(t, filepath.Join(diag, "Runner_old.log"), "old")
	put(t, filepath.Join(diag, "pages", "p_old"), "old")
	put(t, filepath.Join(diag, "Runner_new.log"), "new")
	age(t, filepath.Join(diag, "Runner_old.log"), 8)
	age(t, filepath.Join(diag, "pages", "p_old"), 8)

	var out bytes.Buffer
	e := &env{out: &out, settings: Settings{RunnerRoots: []string{work}, RunnerDiagMaxAge: 7, ArchiveDir: filepath.Join(root, "ar")}}
	e.sweepRunners()
	if !strings.Contains(out.String(), "would remove runner cache") || !strings.Contains(out.String(), "would remove runner logs") || !exists(filepath.Join(work, "_temp")) {
		t.Fatalf("dry run:\n%s", out.String())
	}
	e.yes = true
	e.sweepRunners()
	if exists(filepath.Join(work, "_temp")) || exists(filepath.Join(work, "_tool")) || !exists(filepath.Join(work, "repo", "keep.txt")) {
		t.Fatalf("runner caches:\n%s", out.String())
	}
	if exists(filepath.Join(diag, "Runner_old.log")) || exists(filepath.Join(diag, "pages", "p_old")) || !exists(filepath.Join(diag, "Runner_new.log")) {
		t.Fatalf("runner logs:\n%s", out.String())
	}
}

func TestHistoryArchive(t *testing.T) {
	home := t.TempDir()
	share := filepath.Join(t.TempDir(), "share")
	oldID, newID := "11111111-2222-3333-4444-555555555555", "66666666-2222-3333-4444-555555555555"
	proj := filepath.Join(home, ".claude", "projects", "-p")
	put(t, filepath.Join(proj, oldID+".jsonl"), "old session")
	put(t, filepath.Join(proj, oldID, "tool-results", "r.txt"), "old result")
	put(t, filepath.Join(proj, newID+".jsonl"), "new session")
	put(t, filepath.Join(proj, "memory", "MEMORY.md"), "memory")
	age(t, filepath.Join(proj, "memory", "MEMORY.md"), 400)
	for _, p := range []string{filepath.Join(proj, oldID+".jsonl"), filepath.Join(proj, oldID, "tool-results", "r.txt"), filepath.Join(proj, oldID, "tool-results"), filepath.Join(proj, oldID)} {
		age(t, p, 20)
	}
	codex := filepath.Join(home, ".codex", "sessions", "2026", "11", "01", "rollout.jsonl")
	put(t, codex, "codex old")
	age(t, codex, 20)
	agy := filepath.Join(home, ".gemini", "antigravity", "conversations", "c1")
	put(t, agy, "agy")
	age(t, agy, 8) // older than 7 days, younger than 14

	var out bytes.Buffer
	e := &env{out: &out, userHome: home, settings: Settings{HistoryDir: share, HistoryMaxAge: 14, AgyHistoryMaxAge: 7}}
	e.sweepHistory()
	if !strings.Contains(out.String(), "would archive claude history sessions=2") || !strings.Contains(out.String(), "would archive antigravity") || !strings.Contains(out.String(), "would archive codex") || !exists(filepath.Join(proj, oldID+".jsonl")) || exists(share) {
		t.Fatalf("dry run:\n%s", out.String())
	}
	e.yes = true
	out.Reset()
	e.sweepHistory()
	if exists(filepath.Join(proj, oldID+".jsonl")) || exists(filepath.Join(proj, oldID)) || exists(codex) || exists(agy) {
		t.Fatalf("old sessions kept:\n%s", out.String())
	}
	if !exists(filepath.Join(proj, newID+".jsonl")) || !exists(filepath.Join(proj, "memory", "MEMORY.md")) {
		t.Fatalf("recent session or memory removed:\n%s", out.String())
	}
	tars, _ := filepath.Glob(filepath.Join(share, "claude", "*.tar"))
	if len(tars) != 1 {
		t.Fatalf("tars %v\n%s", tars, out.String())
	}
	f, err := os.Open(tars[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	found := map[string]string{}
	r := tar.NewReader(f)
	for {
		h, err := r.Next()
		if err != nil {
			break
		}
		b, _ := io.ReadAll(r)
		found[h.Name] = string(b)
	}
	if found[".claude/projects/-p/"+oldID+".jsonl"] != "old session" || found[".claude/projects/-p/"+oldID+"/tool-results/r.txt"] != "old result" {
		t.Fatalf("tar content %v", found)
	}
}

func TestHistorySkipsUnmountedShare(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, ".codex", "sessions", "2026", "01", "01", "r.jsonl")
	put(t, p, "x")
	age(t, p, 30)
	var out bytes.Buffer
	e := &env{out: &out, yes: true, userHome: home, settings: Settings{HistoryDir: "/Volumes/fm-hygiene-no-such-share/h", HistoryMaxAge: 14, AgyHistoryMaxAge: 7}}
	e.sweepHistory()
	if !exists(p) || !strings.Contains(out.String(), "skip codex history: archive volume /Volumes/fm-hygiene-no-such-share is not mounted") {
		t.Fatalf("share not mounted:\n%s", out.String())
	}
}

func TestLoadSettingsNewKeys(t *testing.T) {
	f := filepath.Join(t.TempDir(), "hygiene")
	put(t, f, "runner-diag-max-age-days 3\nno-mistakes-eval-max-age-days 9\nno-mistakes-logs-max-age-days 4\nhistory-max-age-days 10\nantigravity-history-max-age-days 5\nhistory-dir /x/h\nproject-root /x/p\n")
	s, err := LoadSettings(f, "/home/u", "")
	if err != nil || s.RunnerDiagMaxAge != 3 || s.EvalMaxAge != 9 || s.LogsMaxAge != 4 || s.HistoryMaxAge != 10 || s.AgyHistoryMaxAge != 5 || s.HistoryDir != "/x/h" || s.ProjectRoot != "/x/p" {
		t.Fatalf("%+v %v", s, err)
	}
	d, _ := LoadSettings(f+".absent", "/home/u", "")
	if d.RunnerDiagMaxAge != 7 || d.LogsMaxAge != 7 || d.EvalMaxAge != 14 || d.HistoryMaxAge != 14 || d.AgyHistoryMaxAge != 7 || d.EvidenceMaxAge != 2 {
		t.Fatalf("defaults %+v", d)
	}
}
