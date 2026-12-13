package rebootrecovery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseBootTime(t *testing.T) {
	for in, want := range map[string]int64{
		"{ sec = 1797000000, usec = 12 } Sun Dec 13 00:00:00 2026": 1797000000,
		"cpu 1 2 3\nbtime 1797000123\nprocesses 9\n":               1797000123,
	} {
		if got, ok := ParseBootTime(in); !ok || got != want {
			t.Errorf("ParseBootTime(%q)=%d,%v want %d", in, got, ok, want)
		}
	}
	if _, ok := ParseBootTime("junk"); ok {
		t.Error("junk parsed")
	}
}

func TestDetectMarksOnlyALaterBootAndKeepsItPending(t *testing.T) {
	state := t.TempDir()
	if p, _ := Detect(state, 1000); p {
		t.Fatal("first run must only record the baseline")
	}
	if p, _ := Detect(state, 1030); p {
		t.Fatal("boot-time jitter inside the tolerance must not count as a restart")
	}
	if p, _ := Detect(state, 5000); !p {
		t.Fatal("a later boot must mark a restart pending")
	}
	if p, _ := Detect(state, 5000); !p {
		t.Fatal("the restart must stay pending until cleared")
	}
	if err := Clear(state); err != nil || Pending(state) {
		t.Fatalf("clear failed: %v", err)
	}
	if p, _ := Detect(state, 5000); p {
		t.Fatal("same boot after clearing must not re-mark")
	}
}

func TestCandidatesAndRelaunch(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	bin := filepath.Join(root, "bin")
	state := filepath.Join(home, "state")
	for _, d := range []string{bin, state} {
		os.MkdirAll(d, 0o755)
	}
	write := func(p, s string) { os.WriteFile(p, []byte(s), 0o755) }
	// The stub backend treats a window named "alive-*" as alive.
	write(filepath.Join(bin, "fm-backend.sh"), `fm_meta_get() { grep "^$2=" "$1" | tail -1 | cut -d= -f2-; }
fm_backend_of_meta() { echo tmux; }
fm_backend_target_of_meta() { fm_meta_get "$1" window; }
fm_backend_target_exists() { case "$2" in alive-*) return 0;; *) return 1;; esac; }
`)
	write(filepath.Join(bin, "fm-crew-state.sh"), `#!/bin/sh
case "$1" in fin) echo "state: done · source: status-log";; run) echo "state: working · source: run-step";; *) echo "state: unknown · source: none";; esac
`)
	write(filepath.Join(bin, "fm-control.sh"), "#!/bin/sh\necho \"$@\" >> \"$FM_HOME/control.log\"\n[ \"$1\" != bad ]\n")
	meta := func(id, extra string) {
		write(filepath.Join(state, id+".meta"), "window=dead-"+id+"\n"+extra)
	}
	meta("lost", "")
	meta("fin", "")
	meta("run", "")
	meta("bad", "")
	write(filepath.Join(state, "up.meta"), "window=alive-up\n")
	meta("mate", "kind=secondmate\n")
	meta("parked", "")
	write(filepath.Join(state, "parked.pane-park"), "")
	e := Env{Home: home, Root: root}
	var got []string
	for _, c := range e.Candidates() {
		got = append(got, c.ID+":"+c.Skip)
	}
	want := "bad:,fin:done,lost:,run:run-active"
	if strings.Join(got, ",") != want {
		t.Fatalf("candidates=%v want %s", got, want)
	}
	os.WriteFile(filepath.Join(state, ".reboot-recovery"), nil, 0o644)
	lines, ok := e.Relaunch("host restarted")
	if ok || !Pending(state) {
		t.Fatalf("a failed relaunch must report failure and keep the restart pending: %v", lines)
	}
	log, _ := os.ReadFile(filepath.Join(home, "control.log"))
	if strings.Count(string(log), "relaunch --note host restarted") != 2 || strings.Contains(string(log), "fin ") || strings.Contains(string(log), "run ") {
		t.Fatalf("control log wrong:\n%s", log)
	}
	os.Remove(filepath.Join(state, "bad.meta"))
	if _, ok := e.Relaunch("again"); !ok || Pending(state) {
		t.Fatal("a clean relaunch must clear the pending restart")
	}
}
