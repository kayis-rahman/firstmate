package hygiene

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ---- process table, as the build-cache and helper routines read it ----

// psProc is one row of "ps -axo pid=,ppid=,etime=,cputime=,command=".
type psProc struct {
	pid, ppid int
	age       time.Duration
	cpu       string // cumulative CPU time as ps prints it: equal readings mean no work between them
	cmd       string
}

var psProcLine = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s+(\S+)\s+(\S+)\s+(\S.*?)\s*$`)

// ParseProcs reads "ps -axo pid=,ppid=,etime=,cputime=,command=". A line that
// does not have that shape is ignored.
func ParseProcs(out string) (procs []psProc) {
	for _, line := range strings.Split(out, "\n") {
		m := psProcLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		age, ok := parseEtime(m[3])
		if !ok {
			continue
		}
		pid, _ := strconv.Atoi(m[1])
		ppid, _ := strconv.Atoi(m[2])
		procs = append(procs, psProc{pid, ppid, age, m[4], m[5]})
	}
	return procs
}

// parseEtime reads ps's elapsed time: [[dd-]hh:]mm:ss.
func parseEtime(s string) (time.Duration, bool) {
	days := 0
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n < 0 {
			return 0, false
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var v [3]int // hours, minutes, seconds
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return 0, false
		}
		v[3-len(parts)+i] = n
	}
	return time.Duration(days)*24*time.Hour + time.Duration(v[0])*time.Hour + time.Duration(v[1])*time.Minute + time.Duration(v[2])*time.Second, true
}

func listProcs() ([]psProc, error) {
	out, err := run(30*time.Second, "/", "env", "LC_ALL=C", "ps", "-ww", "-axo", "pid=,ppid=,etime=,cputime=,command=")
	if err != nil {
		return nil, errPS(err)
	}
	return ParseProcs(out), nil
}

func errPS(err error) error { return fmt.Errorf("ps failed: %w", err) }

// procCwds reads the working folder of each pid with one lsof call. A pid it
// cannot read is simply absent.
func procCwds(pids []int) map[int]string {
	out := map[int]string{}
	if len(pids) == 0 {
		return out
	}
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	text, _ := run(time.Minute, "/", "lsof", "-nP", "-w", "-a", "-d", "cwd", "-Fpn", "-p", strings.Join(list, ","))
	pid := 0
	for _, l := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(l, "p"):
			pid, _ = strconv.Atoi(l[1:])
		case strings.HasPrefix(l, "n/") && pid > 0:
			out[pid] = l[1:]
		}
	}
	return out
}

// exeBase is the executable's file name from a ps command line, judged before
// the first flag so that a shell or agent whose arguments merely mention a tool
// is not taken for it.
func exeBase(cmd string) string {
	head, _, _ := strings.Cut(cmd, " -")
	if i := strings.LastIndex(head, "/"); i >= 0 {
		head = head[i+1:]
	}
	if f := strings.Fields(head); len(f) > 0 {
		return f[0]
	}
	return ""
}

// Signalling and waiting are variables so tests can observe them without
// touching a real process.
var (
	signalProc = syscall.Kill
	settleWait = 3 * time.Second
	sampleGap  = 2 * time.Second
)

func selfPID() int { return os.Getpid() }

func procAlive(pid int) bool {
	err := signalProc(pid, 0)
	return err == nil || err == syscall.EPERM
}

// waitGone polls until pid has exited or settleWait has passed.
func waitGone(pid int) bool {
	deadline := time.Now().Add(settleWait)
	for {
		if !procAlive(pid) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}
