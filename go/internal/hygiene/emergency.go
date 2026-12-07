package hygiene

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ---- emergency reserve ----

// reserveMagic starts every reserve file, so a mistyped reserve-file path is
// never deleted or overwritten.
const reserveMagic = "firstmate disk reserve: safe to delete when the disk is full\n"

// internalVolume is the volume the emergency level watches. On APFS it shares
// its free space with the data volume.
const internalVolume = "/"

func (e *env) reservePath() string {
	if e.settings.ReserveFile != "" {
		return e.settings.ReserveFile
	}
	return filepath.Join(e.state, "disk-reserve")
}

// reserveSize returns the size of our reserve file at p, and false when there is
// no file of ours there.
func reserveSize(p string) (int64, bool) {
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	f, err := os.Open(p)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	head := make([]byte, len(reserveMagic))
	if _, err := io.ReadFull(f, head); err != nil || string(head) != reserveMagic {
		return 0, false
	}
	return info.Size(), true
}

// writeReserve allocates real blocks: the content is written, never a hole.
func writeReserve(p string, size int64) (err error) {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p+".partial", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		f.Close()
		os.Remove(f.Name())
	}()
	block := make([]byte, 1<<20)
	if _, err := rand.Read(block); err != nil {
		return err
	}
	copy(block, reserveMagic)
	for left := size; left > 0; left -= int64(len(block)) {
		if _, err := f.Write(block[:min(left, int64(len(block)))]); err != nil {
			return err
		}
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}

// sweepReserve recreates the reserve file once free space is comfortably above
// the alarm: the reserve plus the alarm plus the alarms margin.
func (e *env) sweepReserve() {
	size := int64(e.settings.ReserveGB * float64(gb))
	if size <= 0 {
		fmt.Fprintln(e.out, "reserve: off (set reserve-gb in config/hygiene)")
		return
	}
	p := e.reservePath()
	if have, ok := reserveSize(p); ok {
		fmt.Fprintf(e.out, "reserve: %s size=%s (the emergency step frees it first)\n", p, human(have))
		return
	}
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(e.out, "skip reserve %s: something else is at that path\n", p)
		return
	}
	dir := filepath.Dir(p)
	for !exists(dir) && dir != filepath.Dir(dir) {
		dir = filepath.Dir(dir)
	}
	free, ok := freeBytes(dir)
	need := size + (e.ladder.alarm+clearMarginGB)*gb
	switch {
	case !ok:
		fmt.Fprintf(e.out, "skip reserve %s: free space is unknown\n", p)
	case free < need:
		fmt.Fprintf(e.out, "skip reserve %s: free %s, recreated at %s or more\n", p, human(free), human(need))
	case !e.yes:
		fmt.Fprintf(e.out, "would create reserve %s size=%s\n", p, human(size))
	default:
		if err := writeReserve(p, size); err != nil {
			fmt.Fprintf(e.out, "skip reserve %s: %v\n", p, err)
			return
		}
		fmt.Fprintf(e.out, "created reserve %s size=%s\n", p, human(size))
	}
}

// ---- emergency step ----

type proc struct {
	pid, ppid         int
	stat, start, comm string
}

var psLine = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s+(\S+)\s+(\S+\s+\S+\s+\S+\s+[\d:]+\s+\d+)\s+(.+?)\s*$`)

// ParsePS reads "ps -axo pid=,ppid=,stat=,lstart=,comm=" in the C locale.
func ParsePS(out string) (procs []proc) {
	for _, line := range strings.Split(out, "\n") {
		if m := psLine.FindStringSubmatch(line); m != nil {
			pid, _ := strconv.Atoi(m[1])
			ppid, _ := strconv.Atoi(m[2])
			procs = append(procs, proc{pid, ppid, m[3], m[4], m[5]})
		}
	}
	return procs
}

func processes() ([]proc, error) {
	out, err := run(30*time.Second, "/", "env", "LC_ALL=C", "ps", "-axo", "pid=,ppid=,stat=,lstart=,comm=")
	if err != nil {
		return nil, fmt.Errorf("ps failed: %w", err)
	}
	return ParsePS(out), nil
}

// testProcess judges the executable only, so a shell or agent whose arguments
// merely mention xcodebuild is never matched.
func testProcess(comm string) bool {
	switch base := filepath.Base(comm); base {
	case "xcodebuild", "xctest", "XCTRunner":
		return true
	default:
		return strings.HasSuffix(base, "-Runner") && strings.Contains(comm, "-Runner.app/")
	}
}

// PauseTargets is every Xcode build and simulator test process with all of its
// descendants (the build service and compilers do the writing), parents first.
func PauseTargets(procs []proc) (out []proc) {
	children := map[int][]proc{}
	for _, p := range procs {
		children[p.ppid] = append(children[p.ppid], p)
	}
	seen := map[int]bool{os.Getpid(): true}
	var add func(p proc)
	add = func(p proc) {
		if p.pid <= 1 || seen[p.pid] {
			return
		}
		seen[p.pid] = true
		out = append(out, p)
		for _, c := range children[p.pid] {
			add(c)
		}
	}
	for _, p := range procs {
		if testProcess(p.comm) {
			add(p)
		}
	}
	return out
}

func (e *env) pausedFile() string { return filepath.Join(e.state, ".disk-paused") }

// paused reads the processes this home stopped, keyed "pid<TAB>start time".
func (e *env) paused() map[string]bool {
	data, _ := os.ReadFile(e.pausedFile())
	out := map[string]bool{}
	for _, l := range lines(string(data)) {
		out[l] = true
	}
	return out
}

func pauseKey(p proc) string { return fmt.Sprintf("%d\t%s", p.pid, p.start) }

// pause stops the test processes. Each one is recorded before it is stopped, so
// nothing is ever stopped that cannot be resumed. A process already stopped by
// someone else is left to them.
func (e *env) pause() string {
	procs, err := processes()
	if err != nil {
		return "could not pause test processes: " + err.Error()
	}
	record := e.paused()
	var stop []proc
	for _, p := range PauseTargets(procs) {
		if !strings.HasPrefix(p.stat, "T") {
			stop = append(stop, p)
			record[pauseKey(p)] = true
		}
	}
	if len(stop) > 0 {
		var b bytes.Buffer
		for k := range record {
			b.WriteString(k + "\n")
		}
		tmp := e.pausedFile() + ".tmp"
		err := os.WriteFile(tmp, b.Bytes(), 0o644)
		if err == nil {
			err = os.Rename(tmp, e.pausedFile())
		}
		if err != nil {
			return "did not pause test processes: cannot record them: " + err.Error()
		}
		for _, p := range stop {
			_ = syscall.Kill(p.pid, syscall.SIGSTOP)
		}
	}
	if len(record) == 0 {
		return "no test process to pause"
	}
	return fmt.Sprintf("paused %d test processes (resumed at %dGB free; by hand: kill -CONT the pids in %s)", len(record), e.ladder.kept, e.pausedFile())
}

// resume continues what pause stopped. The start time guards a reused pid.
func (e *env) resume() string {
	record := e.paused()
	if len(record) == 0 {
		return ""
	}
	procs, err := processes()
	if err != nil {
		return "could not resume paused processes: " + err.Error()
	}
	n := 0
	for _, p := range procs {
		if record[pauseKey(p)] && syscall.Kill(p.pid, syscall.SIGCONT) == nil {
			n++
		}
	}
	_ = os.Remove(e.pausedFile())
	return fmt.Sprintf("resumed %d test processes", n)
}

// emergency is the watcher's step. It prints one line: the level (critical,
// hold, clear, or unknown), a tab, and what it did. Under the emergency level it
// frees the reserve first, then pauses test processes when emergency-pause is
// on. Paused processes resume at the kept minimum. Nothing is killed.
func (e *env) emergency() {
	free, ok := freeBytes(internalVolume)
	if !ok {
		fmt.Fprintf(e.out, "unknown\t%s free space is unavailable\n", internalVolume)
		return
	}
	level, notes := "hold", []string{fmt.Sprintf("%s free %s", internalVolume, human(free))}
	switch {
	case free < e.ladder.emergency*gb:
		level = "critical"
		notes[0] += fmt.Sprintf(", under the %dGB emergency level", e.ladder.emergency)
		p := e.reservePath()
		if size, ok := reserveSize(p); ok && e.settings.ReserveGB > 0 {
			switch {
			case !e.yes:
				notes = append(notes, "would free the reserve "+p)
			case os.Remove(p) == nil:
				notes = append(notes, fmt.Sprintf("freed the %s reserve", human(size)))
			default:
				notes = append(notes, "could not free the reserve "+p)
			}
		}
		switch {
		case !e.settings.EmergencyPause:
			notes = append(notes, "nothing paused (emergency-pause is off)")
		case !e.yes:
			procs, _ := processes()
			notes = append(notes, fmt.Sprintf("would pause %d test processes", len(PauseTargets(procs))))
		default:
			notes = append(notes, e.pause())
		}
	case free >= e.ladder.kept*gb:
		level = "clear"
		if e.yes {
			if note := e.resume(); note != "" {
				notes = append(notes, note)
			}
		}
	}
	if e.settingsErr != nil {
		notes = append(notes, "config/hygiene is unreadable, so no reserve or pause: "+e.settingsErr.Error())
	}
	fmt.Fprintf(e.out, "%s\t%s\n", level, strings.Join(notes, "; "))
}
