package panepark

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeHost struct {
	states    map[string]string
	busy      map[string]string
	dirty     map[string]bool
	blocks    map[string][]Block
	leaseErr  error
	closeErr  error
	spawning  bool
	runActive bool
	locked    func(string) error
	prHead    string
	triggers  []string
	prClosed  bool
	relaunch  func(id, note string) (string, error)

	closed, woken, leased, parkResumed []string
}

func (f *fakeHost) AgentState(t string) string {
	if s, ok := f.states[t]; ok {
		return s
	}
	return "dead"
}
func (f *fakeHost) BusyShell(t string) (string, error) { return f.busy[t], nil }
func (f *fakeHost) Close(t, _ string) error {
	if f.closeErr != nil {
		return f.closeErr
	}
	f.closed = append(f.closed, t)
	f.states[t] = "missing"
	return nil
}
func (f *fakeHost) RunActive(string) (bool, error)          { return f.runActive, nil }
func (f *fakeHost) SessionBlocks(s string) ([]Block, error) { return f.blocks[s], nil }
func (f *fakeHost) GitStatus(w string) (bool, string, error) {
	return f.dirty[w], "0123456789abcdef", nil
}
func (f *fakeHost) Lease(id string) (string, error) {
	f.leased = append(f.leased, id)
	return "yes", f.leaseErr
}
func (f *fakeHost) Triggers(_, head string, _ int64) (string, bool, []string, error) {
	if head == "" {
		head = f.prHead
	}
	return head, !f.prClosed, f.triggers, nil
}
func (f *fakeHost) CloseLocked(id string) error { return f.locked(id) }
func (f *fakeHost) Wake(id, reason string) error {
	f.woken = append(f.woken, id+": "+reason)
	return nil
}
func (f *fakeHost) Relaunch(id, note string) (string, error) { return f.relaunch(id, note) }
func (f *fakeHost) SpawnRunning() bool                       { return f.spawning }
func (f *fakeHost) ParkResume(id, trigger string) (string, error) {
	f.parkResumed = append(f.parkResumed, id+": "+trigger)
	return "relaunched " + id, nil
}

type world struct {
	t    *testing.T
	dir  string
	host *fakeHost
	lane *Lane
	now  time.Time
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, dir: t.TempDir(), now: time.Now().Add(time.Hour)}
	w.host = &fakeHost{states: map[string]string{}, busy: map[string]string{}, dirty: map[string]bool{}, blocks: map[string][]Block{}}
	w.lane = &Lane{State: w.dir, Host: w.host, Now: func() time.Time { return w.now }, Grace: time.Minute, ShellGrace: 10 * time.Minute}
	w.host.locked = w.lane.Close
	return w
}

func (w *world) put(name, content string) {
	w.t.Helper()
	path := filepath.Join(w.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) task(id string, extra ...string) string {
	target := "aaaa:" + id
	w.put(id+".meta", "backend=rex\nkind=ship\nwindow="+target+"\nworktree=/wt/"+id+"\n"+strings.Join(extra, "\n")+"\n")
	return target
}

func (w *world) sweep() {
	w.t.Helper()
	if err := w.lane.Sweep(); err != nil {
		w.t.Fatal(err)
	}
}

// twice runs the two sightings a close needs.
func (w *world) twice() {
	w.sweep()
	w.now = w.now.Add(11 * time.Minute)
	w.sweep()
}

func (w *world) reports() string {
	m, _ := filepath.Glob(filepath.Join(w.dir, ".review-park-report-*"))
	var all string
	for _, p := range m {
		data, _ := os.ReadFile(p)
		all += string(data)
	}
	return all
}

func TestClosesExitedCleanWorkerOnSecondSighting(t *testing.T) {
	w := newWorld(t)
	target := w.task("a")
	w.put("a.status", "done [at=1]: ready\n")
	w.sweep()
	if len(w.host.closed) != 0 {
		t.Fatal("closed on first sighting")
	}
	w.now = w.now.Add(2 * time.Minute)
	w.sweep()
	if len(w.host.closed) != 1 || w.host.closed[0] != target || len(w.host.leased) != 1 {
		t.Fatalf("closed=%v leased=%v", w.host.closed, w.host.leased)
	}
	rec, err := readKV(w.lane.record("a"))
	if err != nil || rec["target"] != target || rec["pending"] != "" || rec["slot_leased"] != "yes" {
		t.Fatalf("record %v %v", rec, err)
	}
	if got := w.reports(); !strings.Contains(got, "pane-closed a:") || !strings.Contains(got, "done [at=1]: ready") {
		t.Fatalf("report %q", got)
	}
	w.sweep()
	if len(w.host.closed) != 1 || len(w.host.woken) != 0 {
		t.Fatalf("a parked worker was touched again: %v %v", w.host.closed, w.host.woken)
	}
}

func TestKeepsPanesItMustNotClose(t *testing.T) {
	cases := map[string]func(w *world, target string){
		"live agent":         func(w *world, tg string) { w.host.states[tg] = "alive" },
		"ambiguous":          func(w *world, tg string) { w.host.states[tg] = "ambiguous" },
		"unreadable":         func(w *world, tg string) { w.host.states[tg] = "unreadable" },
		"gone already":       func(w *world, tg string) { w.host.states[tg] = "missing" },
		"uncommitted":        func(w *world, _ string) { w.host.dirty["/wt/a"] = true },
		"unread message":     func(w *world, _ string) { w.put("a.inbox/001.msg", "x") },
		"running program":    func(w *world, tg string) { w.host.busy[tg] = "sleep" },
		"validation active":  func(w *world, _ string) { w.host.runActive = true },
		"lease refused":      func(w *world, _ string) { w.host.leaseErr = errors.New("no lease") },
		"review park midway": func(w *world, _ string) { w.put("a.review-park", "pending=1\n") },
		"cleanup pending":    func(w *world, _ string) { w.put("a.backlog-close", "") },
		"secondmate":         func(w *world, _ string) { w.put("a.meta", "backend=rex\nkind=secondmate\nwindow=aaaa:a\n") },
		"other backend":      func(w *world, _ string) { w.put("a.meta", "backend=tmux\nwindow=s:a\n") },
		"lock busy":          func(w *world, _ string) { w.host.locked = func(string) error { return ErrBusy } },
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			target := w.task("a")
			arrange(w, target)
			w.twice()
			w.sweep()
			if len(w.host.closed) != 0 || exists(w.lane.record("a")) {
				t.Fatalf("closed %v", w.host.closed)
			}
			if got := w.reports(); strings.Count(got, "pane-kept a:") > 1 {
				t.Fatalf("reported more than once: %q", got)
			}
		})
	}
}

func TestReportsWhyADeadPaneStaysOpenOnce(t *testing.T) {
	w := newWorld(t)
	w.task("a")
	w.host.dirty["/wt/a"] = true
	w.twice()
	w.sweep()
	if got := w.reports(); strings.Count(got, "pane-kept a:") != 1 || !strings.Contains(got, "uncommitted changes") {
		t.Fatalf("report %q", got)
	}
}

func TestSlotClaimedByAnotherTaskStaysOpen(t *testing.T) {
	w := newWorld(t)
	slot := t.TempDir()
	wt := filepath.Join(slot, "repo")
	os.Mkdir(wt, 0o755)
	os.WriteFile(filepath.Join(slot, ".fm-slot-owner"), []byte("task=other\nhome=/h\n"), 0o644)
	w.task("a")
	w.put("a.meta", "backend=rex\nwindow=aaaa:a\nworktree="+wt+"\n")
	w.twice()
	if len(w.host.closed) != 0 || !strings.Contains(w.reports(), "claimed by task other") {
		t.Fatalf("closed=%v reports=%q", w.host.closed, w.reports())
	}
}

func TestReviewParkedLaneClosesAndLeavesReviewToThePark(t *testing.T) {
	w := newWorld(t)
	w.task("a", "pr=https://github.com/o/r/pull/1")
	w.put("a.review-park", "pr=https://github.com/o/r/pull/1\n")
	w.put("a.check.sh", "")
	w.twice()
	w.host.triggers = []string{"changes were requested"}
	w.sweep()
	w.sweep()
	if len(w.host.closed) != 1 || len(w.host.woken) != 0 {
		t.Fatalf("closed=%v woken=%v", w.host.closed, w.host.woken)
	}
}

func TestFailedCloseLeavesNoRecord(t *testing.T) {
	w := newWorld(t)
	w.task("a")
	w.host.closeErr = errors.New("still open")
	w.twice()
	if exists(w.lane.record("a")) || !strings.Contains(w.reports(), "could not be closed") {
		t.Fatalf("reports %q", w.reports())
	}
}

func TestWakesOnWaitingInstruction(t *testing.T) {
	w := newWorld(t)
	w.task("a")
	w.twice()
	w.put("a.inbox/001.msg", "turn granted")
	w.sweep()
	if len(w.host.woken) != 1 || !strings.HasPrefix(w.host.woken[0], "a: ") {
		t.Fatalf("woken %v", w.host.woken)
	}
	// A failed relaunch is not retried automatically, only explicitly.
	w.put("a.pane-park", "target=aaaa:a\nerror=1\n")
	w.host.woken = nil
	w.sweep()
	if err := w.lane.Wake("a", "auto", true); err != nil || len(w.host.woken) != 0 {
		t.Fatalf("woken %v %v", w.host.woken, err)
	}
	if err := w.lane.Wake("a", "steer", false); err != nil || len(w.host.woken) != 1 {
		t.Fatalf("woken %v %v", w.host.woken, err)
	}
}

func TestWakesOnlyOnNewReviewActivity(t *testing.T) {
	w := newWorld(t)
	w.task("a", "pr=https://github.com/o/r/pull/1")
	w.put("a.check.sh", "")
	w.host.prHead, w.host.triggers = "abc", []string{"checks are failing on abc"}
	w.twice()
	w.sweep() // baseline
	w.sweep()
	if len(w.host.woken) != 0 {
		t.Fatalf("woke on what already held: %v", w.host.woken)
	}
	w.host.triggers = append(w.host.triggers, "new comments from reviewer")
	w.sweep()
	if len(w.host.woken) != 1 || !strings.Contains(w.host.woken[0], "new comments from reviewer") ||
		strings.Contains(w.host.woken[0], "checks are failing") {
		t.Fatalf("woken %v", w.host.woken)
	}
	w.host.woken, w.host.prClosed = nil, true
	w.sweep()
	if len(w.host.woken) != 0 {
		t.Fatalf("a closed PR woke the worker: %v", w.host.woken)
	}
}

func TestCommentSinceCloseWakesOnTheFirstRead(t *testing.T) {
	w := newWorld(t)
	w.task("a", "pr=https://github.com/o/r/pull/1")
	w.put("a.check.sh", "")
	w.host.prHead, w.host.triggers = "abc", []string{"new comments from reviewer"}
	w.twice()
	w.sweep()
	if len(w.host.woken) != 1 {
		t.Fatalf("woken %v", w.host.woken)
	}
}

func TestSettlesRecords(t *testing.T) {
	w := newWorld(t)
	w.task("moved")
	w.put("moved.pane-park", "target=aaaa:old\n")
	w.put("gone.pane-park", "target=aaaa:gone\n")
	target := w.task("half")
	w.put("half.pane-park", "target="+target+"\npending=1\n")
	w.host.states[target] = "missing"
	w.host.states["aaaa:moved"] = "alive"
	w.sweep()
	if exists(w.lane.record("moved")) || exists(w.lane.record("gone")) {
		t.Fatal("obsolete record kept")
	}
	rec, err := readKV(w.lane.record("half"))
	if err != nil || rec["pending"] != "" {
		t.Fatalf("half-done close not finished: %v %v", rec, err)
	}
}

func TestResume(t *testing.T) {
	w := newWorld(t)
	w.task("a")
	w.twice()
	var note string
	w.host.relaunch = func(_, path string) (string, error) {
		data, _ := os.ReadFile(path)
		note = string(data)
		return "error: another lifecycle action is already running for task a", errors.New("exit 1")
	}
	if err := w.lane.Resume("a", "turn granted"); err == nil {
		t.Fatal("busy relaunch reported success")
	}
	if rec, _ := readKV(w.lane.record("a")); rec["error"] != "" {
		t.Fatal("a busy task must stay retryable")
	}
	if !strings.Contains(note, "turn granted") {
		t.Fatalf("note %q", note)
	}
	w.host.relaunch = func(string, string) (string, error) { return "error: account signed out", errors.New("exit 1") }
	if err := w.lane.Resume("a", "turn granted"); err == nil {
		t.Fatal("failed relaunch reported success")
	}
	if rec, _ := readKV(w.lane.record("a")); rec["error"] == "" {
		t.Fatal("failure not recorded")
	}
	if !strings.Contains(w.reports(), "relaunch-failed a (turn granted): error: account signed out") {
		t.Fatalf("reports %q", w.reports())
	}
	w.host.relaunch = func(string, string) (string, error) { return "relaunched a", nil }
	if err := w.lane.Resume("a", "turn granted"); err != nil || exists(w.lane.record("a")) {
		t.Fatalf("record kept after relaunch: %v", err)
	}
	status, _ := os.ReadFile(filepath.Join(w.dir, "a.status"))
	if !strings.Contains(string(status), "relaunched from closed pane: turn granted") {
		t.Fatalf("status %q", status)
	}
	if err := w.lane.Resume("a", "again"); err != nil {
		t.Fatalf("a worker already back must be a no-op: %v", err)
	}
}

func TestReviewParkedLaneResumesThroughThePark(t *testing.T) {
	w := newWorld(t)
	w.task("a")
	w.twice()
	w.put("a.review-park", "pr=x\n")
	if err := w.lane.Resume("a", "turn granted"); err != nil {
		t.Fatal(err)
	}
	if len(w.host.parkResumed) != 1 || exists(w.lane.record("a")) {
		t.Fatalf("park resume %v", w.host.parkResumed)
	}
}

func TestEmptyOwnedShell(t *testing.T) {
	const tg = "s1:b1"
	cases := map[string]struct {
		arrange func(w *world)
		closes  bool
	}{
		"idle untasked":   {func(*world) {}, true},
		"recorded":        {func(w *world) { w.put("x.meta", "backend=rex\nwindow="+tg+"\n"); w.host.states[tg] = "alive" }, false},
		"agent":           {func(w *world) { w.host.states[tg] = "alive" }, false},
		"busy":            {func(w *world) { w.host.busy[tg] = "vim" }, false},
		"two panes":       {func(w *world) { w.host.blocks["session:s1"] = []Block{{"block:b1", ""}, {"block:b2", ""}} }, false},
		"own session":     {func(w *world) { w.lane.OwnSession = "session:s1" }, false},
		"own block":       {func(w *world) { w.lane.OwnBlock = "block:b1" }, false},
		"own mate pane":   {func(w *world) { w.lane.MateID = "shell" }, false},
		"spawn under way": {func(w *world) { w.host.spawning = true }, false},
		"not owned":       {func(w *world) { os.Remove(filepath.Join(w.dir, ".rex-session-owned-s1")) }, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.put(".rex-session-owned-s1", "")
			w.host.blocks["session:s1"] = []Block{{"block:b1", "fm-home-shell"}}
			c.arrange(w)
			w.sweep()
			if len(w.host.closed) != 0 {
				t.Fatal("closed on first sighting")
			}
			w.now = w.now.Add(11 * time.Minute)
			w.sweep()
			if got := len(w.host.closed) == 1; got != c.closes {
				t.Fatalf("closed %v", w.host.closed)
			}
		})
	}
}

func TestBusyUnder(t *testing.T) {
	table := "  10 1 -zsh\n  11 10 /bin/zsh\n  12 10 /opt/gitstatusd-darwin\n  20 1 zsh\n  21 20 /bin/bash\n  22 21 /bin/sleep\n"
	if got := busyUnder(table, 10); got != "" {
		t.Fatalf("bare prompt reads busy: %q", got)
	}
	if got := busyUnder(table, 20); got != "sleep" {
		t.Fatalf("got %q", got)
	}
}
