// Package rebootrecovery detects that the host restarted since the last
// session and plans one shared relaunch for the workers whose endpoints died.
//
// Detection compares the kernel boot time with the value recorded in
// state/.boot-time; a later boot leaves state/.reboot-recovery pending until a
// relaunch clears it. Relaunching is delegated to bin/fm-control.sh, which
// owns the guarded transaction and never discards a worker's local copy.
package rebootrecovery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// bootTolerance absorbs the one-second jitter some kernels show in boot time.
const bootTolerance = 60

var (
	darwinBoot = regexp.MustCompile(`sec\s*=\s*(\d+)`)
	linuxBoot  = regexp.MustCompile(`(?m)^btime\s+(\d+)`)
)

// ParseBootTime extracts the boot epoch from `sysctl -n kern.boottime` (macOS)
// or /proc/stat (Linux) output.
func ParseBootTime(out string) (int64, bool) {
	for _, re := range []*regexp.Regexp{darwinBoot, linuxBoot} {
		if m := re.FindStringSubmatch(out); m != nil {
			n, err := strconv.ParseInt(m[1], 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// BootTime reads the current boot epoch from the host.
func BootTime() (int64, error) {
	if b, err := os.ReadFile("/proc/stat"); err == nil {
		if n, ok := ParseBootTime(string(b)); ok {
			return n, nil
		}
	}
	out, err := exec.Command("sysctl", "-n", "kern.boottime").Output()
	if err != nil {
		return 0, err
	}
	if n, ok := ParseBootTime(string(out)); ok {
		return n, nil
	}
	return 0, errors.New("boot time not readable on this host")
}

func readInt(path string) (int64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n, err == nil
}

// Detect records boot in state/.boot-time and, when it is later than the
// recorded value, marks a restart pending. It reports whether a restart is
// pending. The first run only records the baseline.
func Detect(state string, boot int64) (bool, error) {
	baseline, marker := filepath.Join(state, ".boot-time"), filepath.Join(state, ".reboot-recovery")
	if prev, ok := readInt(baseline); ok && boot > prev+bootTolerance {
		note := fmt.Sprintf("previous_boot=%d\nboot=%d\n", prev, boot)
		if err := os.WriteFile(marker, []byte(note), 0o644); err != nil {
			return false, err
		}
	}
	if err := os.WriteFile(baseline, []byte(fmt.Sprintf("%d\n", boot)), 0o644); err != nil {
		return false, err
	}
	_, err := os.Stat(marker)
	return err == nil, nil
}

// Pending reports whether a detected restart is still awaiting recovery.
func Pending(state string) bool {
	_, err := os.Stat(filepath.Join(state, ".reboot-recovery"))
	return err == nil
}

// Clear removes the pending-restart marker.
func Clear(state string) error {
	err := os.Remove(filepath.Join(state, ".reboot-recovery"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Entry is one direct report whose recorded endpoint is dead.
type Entry struct {
	ID     string
	Skip   string // empty means relaunch; otherwise why it is left alone
	Reason string
}

// Env locates a firstmate home and its code root.
type Env struct {
	Home, Root string
	// Timeout bounds each external read; zero means 10 seconds.
	Timeout time.Duration
}

func (e Env) run(args ...string) (string, int) {
	d := e.Timeout
	if d == 0 {
		d = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "FM_HOME="+e.Home)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() > 0 && ee.ExitCode() < 124 {
		return string(out), ee.ExitCode()
	}
	return string(out), -1 // timed out, killed, or not runnable: unknown, never dead
}

func metaGet(meta, key string) string {
	b, _ := os.ReadFile(meta)
	val := ""
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, key+"="); ok {
			val = v
		}
	}
	return val
}

const aliveScript = `. "$1"; b=$(fm_backend_of_meta "$2"); t=$(fm_backend_target_of_meta "$2"); w=$(fm_meta_get "$2" window); fm_backend_target_exists "$b" "${t:-$w}" "fm-$3"`

// Candidates lists the ship and scout direct reports whose endpoint is
// positively dead, with the reason any of them is not relaunched: a landed or
// parked lane is not a recovery case, and a worker with an active no-mistakes
// run stays supervised instead of duplicated.
func (e Env) Candidates() []Entry {
	metas, _ := filepath.Glob(filepath.Join(e.Home, "state", "*.meta"))
	sort.Strings(metas)
	var out []Entry
	for _, meta := range metas {
		id := strings.TrimSuffix(filepath.Base(meta), ".meta")
		if k := metaGet(meta, "kind"); (k != "" && k != "ship" && k != "scout") || metaGet(meta, "remote_host") != "" {
			continue
		}
		if metaGet(meta, "window") == "" || exists(e.Home, id, ".pane-park") || exists(e.Home, id, ".review-park") {
			continue
		}
		if _, rc := e.run("bash", "-c", aliveScript, "_", filepath.Join(e.Root, "bin", "fm-backend.sh"), meta, id); rc <= 0 {
			continue
		}
		ent := Entry{ID: id}
		line, _ := e.run(filepath.Join(e.Root, "bin", "fm-crew-state.sh"), id)
		switch {
		case strings.Contains(line, "state: done"):
			ent.Skip, ent.Reason = "done", "work already finished; close it through ordinary cleanup"
		case strings.Contains(line, "source: run-step") && strings.Contains(line, "state: working"):
			ent.Skip, ent.Reason = "run-active", "a no-mistakes run is active; keep supervising it"
		}
		out = append(out, ent)
	}
	return out
}

func exists(home, id, suffix string) bool {
	_, err := os.Stat(filepath.Join(home, "state", id+suffix))
	return err == nil
}

// Relaunch relaunches every non-skipped candidate with one shared note through
// bin/fm-control.sh, returning one result line per candidate and whether all
// relaunches succeeded. A fully successful pass clears the pending marker.
func (e Env) Relaunch(note string) ([]string, bool) {
	var lines []string
	ok := true
	for _, c := range e.Candidates() {
		if c.Skip != "" {
			lines = append(lines, fmt.Sprintf("skipped %s (%s)", c.ID, c.Reason))
			continue
		}
		e2 := e
		e2.Timeout = 10 * time.Minute
		out, rc := e2.run(filepath.Join(e.Root, "bin", "fm-control.sh"), c.ID, "relaunch", "--note", note)
		if rc == 0 {
			lines = append(lines, "relaunched "+c.ID)
			continue
		}
		ok = false
		lines = append(lines, fmt.Sprintf("failed %s: %s", c.ID, firstLine(out)))
	}
	if ok {
		_ = Clear(filepath.Join(e.Home, "state"))
	}
	return lines, ok
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
