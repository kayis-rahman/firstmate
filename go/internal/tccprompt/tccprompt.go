// Package tccprompt finds macOS privacy (TCC) permission prompts that sit
// unanswered. A prompt is a dialog owned by a short-lived system helper, so a
// helper process that stays alive past a minimum age means nobody answered it.
package tccprompt

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// helpers are the system processes that own a TCC permission dialog while it
// is on screen: UserNotificationCenter for most privacy prompts and
// universalaccessAuthWarn for the Accessibility one. Both exit when answered.
var helpers = map[string]bool{
	"UserNotificationCenter":  true,
	"universalaccessAuthWarn": true,
}

// Prompt is one live prompt helper process.
type Prompt struct {
	PID    int
	Name   string
	AgeSec int
}

// ParseEtime converts ps etime ([[dd-]hh:]mm:ss) to seconds.
func ParseEtime(s string) (int, bool) {
	s = strings.TrimSpace(s)
	days := 0
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil {
			return 0, false
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	total := 0
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return 0, false
		}
		total = total*60 + n
	}
	return total + days*86400, true
}

// Parse reads `ps -axo pid=,etime=,comm=` output and returns the prompt
// helpers in it, oldest first. Unparseable lines are skipped.
func Parse(psOut string) []Prompt {
	var out []Prompt
	for _, line := range strings.Split(psOut, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		age, ok := ParseEtime(f[1])
		if !ok {
			continue
		}
		name := filepath.Base(strings.Join(f[2:], " "))
		if helpers[name] {
			out = append(out, Prompt{PID: pid, Name: name, AgeSec: age})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AgeSec > out[j].AgeSec })
	return out
}

// Check returns one alert line for each prompt at least minAge seconds old
// that the record at recordPath has not already reported, and rewrites that
// record to the pids still alive so a later prompt alerts again. A missing or
// unreadable record means nothing was reported yet.
func Check(psOut, recordPath string, minAge int) []string {
	seen := map[int]bool{}
	if b, err := os.ReadFile(recordPath); err == nil {
		for _, f := range strings.Fields(string(b)) {
			if n, err := strconv.Atoi(f); err == nil {
				seen[n] = true
			}
		}
	}
	var alerts []string
	var keep []string
	for _, p := range Parse(psOut) {
		if p.AgeSec < minAge {
			continue
		}
		keep = append(keep, strconv.Itoa(p.PID))
		if seen[p.PID] {
			continue
		}
		alerts = append(alerts, fmt.Sprintf("macOS privacy prompt unanswered for %ds (%s pid %d); answer it on the Mac display before it wedges the GUI session", p.AgeSec, p.Name, p.PID))
	}
	if len(keep) == 0 {
		_ = os.Remove(recordPath)
	} else {
		_ = os.WriteFile(recordPath, []byte(strings.Join(keep, "\n")+"\n"), 0o600)
	}
	return alerts
}

// ProcessList runs ps for the live process table.
func ProcessList() (string, error) {
	b, err := exec.Command("ps", "-axo", "pid=,etime=,comm=").Output()
	return string(b), err
}
