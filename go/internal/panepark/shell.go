package panepark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ExitBusy is the glue's status when a lifecycle lock is held.
const ExitBusy = 75

// Shell is the real Host: the shell owners in Bin, git and ps.
type Shell struct {
	Bin, State string
	// Self is this executable, started detached by Wake.
	Self string
}

func run(timeout time.Duration, name string, args ...string) (stdout, combined string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errs strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errs
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Run()
	// A command that succeeded but left a background child holding its pipes
	// still succeeded.
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return out.String(), out.String() + errs.String(), err
}

func failure(combined string, err error) error {
	lines := strings.Split(strings.TrimSpace(combined), "\n")
	if last := lines[len(lines)-1]; last != "" {
		return errors.New(last)
	}
	return err
}

func (s Shell) glue(args ...string) (string, error) {
	out, all, err := run(30*time.Second, filepath.Join(s.Bin, "fm-pane-park.sh"), args...)
	if err != nil {
		return out, failure(all, err)
	}
	return out, nil
}

func (s Shell) AgentState(target string) string {
	out, err := s.glue("backend", "agent-state", target)
	if err != nil {
		return "unreadable"
	}
	return strings.TrimSpace(out)
}

// shells are the programs a bare prompt may keep running under it.
func isShell(name string) bool {
	name = strings.TrimPrefix(filepath.Base(name), "-")
	switch name {
	case "sh", "bash", "zsh", "fish", "dash", "ksh", "csh", "tcsh", "nu":
		return true
	}
	return strings.HasPrefix(name, "gitstatusd") // a prompt theme's helper
}

// busyUnder names the first non-shell descendant of root in a
// "pid ppid command" process table.
func busyUnder(table string, root int) string {
	type proc struct {
		pid  int
		name string
	}
	children := map[int][]proc{}
	for _, line := range strings.Split(table, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		ppid, e2 := strconv.Atoi(f[1])
		if e1 != nil || e2 != nil {
			continue
		}
		children[ppid] = append(children[ppid], proc{pid, strings.Join(f[2:], " ")})
	}
	queue := []int{root}
	seen := map[int]bool{root: true}
	for len(queue) > 0 {
		for _, c := range children[queue[0]] {
			if !isShell(c.name) {
				return filepath.Base(c.name)
			}
			if !seen[c.pid] {
				seen[c.pid] = true
				queue = append(queue, c.pid)
			}
		}
		queue = queue[1:]
	}
	return ""
}

func (s Shell) BusyShell(target string) (string, error) {
	out, err := s.glue("backend", "process", target)
	if err != nil {
		return "", err
	}
	var view struct {
		Foreground *struct {
			PID int `json:"pid"`
		} `json:"foreground"`
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		return "", fmt.Errorf("unreadable process view: %w", err)
	}
	if view.Foreground == nil {
		return "", nil // the pane's program has exited
	}
	table, all, err := run(15*time.Second, "ps", "-axo", "pid=,ppid=,comm=")
	if err != nil {
		return "", failure(all, err)
	}
	return busyUnder(table, view.Foreground.PID), nil
}

func (s Shell) Close(target, label string) error {
	_, err := s.glue("backend", "kill", target, label)
	return err
}

func (s Shell) SessionBlocks(session string) ([]Block, error) {
	out, err := s.glue("backend", "session-view", session)
	if err != nil {
		return nil, err
	}
	var view struct {
		Windows []struct {
			Layers []struct {
				Blocks []struct {
					ID    string `json:"block_id"`
					Label string `json:"label"`
				} `json:"blocks"`
			} `json:"layers"`
		} `json:"windows"`
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		return nil, fmt.Errorf("unreadable session view: %w", err)
	}
	var blocks []Block
	for _, w := range view.Windows {
		for _, layer := range w.Layers {
			for _, b := range layer.Blocks {
				blocks = append(blocks, Block{b.ID, b.Label})
			}
		}
	}
	// Detached blocks are absent from the view but still running.
	out, err = s.glue("backend", "session-blocks", session)
	if err != nil {
		return nil, err
	}
	var list struct {
		Blocks []json.RawMessage `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("unreadable block list: %w", err)
	}
	if len(list.Blocks) != len(blocks) {
		return nil, fmt.Errorf("session %s holds detached blocks", session)
	}
	return blocks, nil
}

func (s Shell) GitStatus(worktree string) (bool, string, error) {
	status, all, err := run(30*time.Second, "git", "-C", worktree, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return false, "", failure(all, err)
	}
	head, all, err := run(15*time.Second, "git", "-C", worktree, "rev-parse", "HEAD")
	if err != nil {
		return false, "", failure(all, err)
	}
	return strings.TrimSpace(status) != "", strings.TrimSpace(head), nil
}

func (s Shell) RunActive(id string) (bool, error) {
	out, all, err := run(time.Minute, filepath.Join(s.Bin, "fm-crew-state.sh"), id)
	if err != nil {
		return false, failure(all, err)
	}
	return strings.HasPrefix(out, "state: working · source: run-step") ||
		strings.HasPrefix(out, "state: parked · source: run-step"), nil
}

func (s Shell) Lease(id string) (string, error) {
	out, all, err := run(2*time.Minute, filepath.Join(s.Bin, "fm-park.sh"), "lease", id)
	if err != nil {
		return "", failure(all, err)
	}
	return strings.TrimSpace(out), nil
}

func (s Shell) Triggers(pr, head string, since int64) (string, bool, []string, error) {
	out, all, err := run(time.Minute, filepath.Join(s.Bin, "fm-park.sh"), "triggers", pr, head, strconv.FormatInt(since, 10))
	if err != nil {
		return "", false, nil, failure(all, err)
	}
	prHead, body, _ := strings.Cut(out, "\n")
	var result struct {
		State    string   `json:"state"`
		Triggers []string `json:"triggers"`
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		return "", false, nil, fmt.Errorf("unreadable review activity: %w", err)
	}
	return prHead, result.State == "open", result.Triggers, nil
}

func (s Shell) CloseLocked(id string) error {
	_, all, err := run(5*time.Minute, filepath.Join(s.Bin, "fm-pane-park.sh"), "locked", id)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == ExitBusy {
		return ErrBusy
	}
	if err != nil {
		return failure(all, err)
	}
	return nil
}

func (s Shell) ParkResume(id, trigger string) (string, error) {
	_, all, err := run(16*time.Minute, filepath.Join(s.Bin, "fm-park.sh"), "resume", id, "--trigger", trigger)
	return all, err
}

// Wake starts "resume" in its own session with stdio closed, so it outlives
// the sender or watcher that started it.
func (s Shell) Wake(id, reason string) error {
	cmd := exec.Command(s.Self, "resume", id, "--reason", reason)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func (s Shell) Relaunch(id, noteFile string) (string, error) {
	_, all, err := run(15*time.Minute, filepath.Join(s.Bin, "fm-control.sh"), id, "relaunch", "--note-file", noteFile)
	return all, err
}

func (s Shell) SpawnRunning() bool {
	locks, _ := filepath.Glob(filepath.Join(s.State, ".spawn-*.lock"))
	for _, lock := range locks {
		data, err := os.ReadFile(filepath.Join(lock, "pid"))
		if err != nil {
			return true // a lock being taken right now
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err == nil && pid > 0 && !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return true
		}
	}
	return false
}
