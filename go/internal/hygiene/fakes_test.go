package hygiene

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeTools puts stub ps and lsof first on PATH. ps answers the structured form
// (pid, ppid, etime, cputime, command) from structured, and from structured2 on
// its second and later structured reads; any other ps call gets plain. lsof
// answers every call with cwd (a "-Fpn" listing). It returns the stub folder.
func fakeTools(t *testing.T, structured, structured2, plain, cwd string) string {
	t.Helper()
	d := t.TempDir()
	put(t, filepath.Join(d, "structured.txt"), structured)
	if structured2 != "" {
		put(t, filepath.Join(d, "structured2.txt"), structured2)
	}
	put(t, filepath.Join(d, "plain.txt"), plain)
	put(t, filepath.Join(d, "cwd.txt"), cwd)
	stub := func(name, body string) {
		put(t, filepath.Join(d, "bin", name), "#!/bin/sh\nD='"+d+"'\n"+body)
		if err := os.Chmod(filepath.Join(d, "bin", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stub("ps", `case "$*" in
  *etime=*)
    n=$(cat "$D/n" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$D/n"
    if [ "$n" -ge 2 ] && [ -f "$D/structured2.txt" ]; then cat "$D/structured2.txt"; else cat "$D/structured.txt"; fi ;;
  *) cat "$D/plain.txt" ;;
esac
`)
	stub("lsof", `cat "$D/cwd.txt"; exit 1
`)
	t.Setenv("PATH", filepath.Join(d, "bin")+":"+os.Getenv("PATH"))
	return d
}

// quick makes the waits in the routines instant for one test and records the
// signals sent. A pid counts as gone once gone returns true for it.
func quick(t *testing.T, gone func(pid int) bool) *[][2]int {
	t.Helper()
	oldSig, oldSettle, oldGap := signalProc, settleWait, sampleGap
	var sent [][2]int
	signalProc = func(pid int, sig syscall.Signal) error {
		if sig == 0 {
			if gone(pid) {
				return syscall.ESRCH
			}
			return nil
		}
		sent = append(sent, [2]int{pid, int(sig)})
		return nil
	}
	settleWait, sampleGap = 50*time.Millisecond, 0
	t.Cleanup(func() { signalProc, settleWait, sampleGap = oldSig, oldSettle, oldGap })
	return &sent
}

func testEnv(t *testing.T, yes bool) (*env, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	home := t.TempDir()
	e := &env{out: &out, yes: yes, userHome: home, home: home, cwd: "/nowhere", root: "/nowhere"}
	e.settings.ScratchIdleMin = 120
	e.settings.ArchiveDir = filepath.Join(home, "archive")
	return e, &out
}

func lineWith(out, sub string) bool { return strings.Contains(out, sub) }
