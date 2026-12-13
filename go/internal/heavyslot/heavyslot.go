// Package heavyslot is the fleet-wide queue for heavy local jobs (Godot,
// xcodebuild, emulators, gradle, remotion). One machine-wide state file holds
// the current holders and a FIFO queue of waiters. Every read-modify-write runs
// under a short flock(2) on a guard file, so a crashed process never leaves the
// guard held. Entries whose process is gone are pruned on every pass, so a dead
// holder or a dead waiter releases its place automatically.
package heavyslot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ErrTimeout is returned by Acquire when the wait budget ran out.
var ErrTimeout = errors.New("heavyslot: timed out waiting for a heavy slot")

// ErrDisk is returned by Acquire when the job would not leave the configured
// disk space free.
var ErrDisk = errors.New("heavyslot: refused for low disk")

// Entry is one holder or waiter.
type Entry struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	PID   int    `json:"pid"`   // process whose liveness keeps the entry
	Since int64  `json:"since"` // unix seconds the entry was created (waiter) or promoted (holder)
	// Notified is set once the long-hold notice for this holder was handed out.
	Notified bool `json:"notified,omitempty"`
}

// State is the persisted slot state; Queue order is service order.
type State struct {
	Holders []Entry `json:"holders"`
	Queue   []Entry `json:"queue"`
}

// Lock operates on one slot directory.
type Lock struct {
	Dir   string
	Cfg   Config
	Poll  time.Duration
	Alive func(pid int) bool
	Now   func() time.Time
	// Free reports the free GB on the volumes a job writes to.
	Free func() (int, error)
}

// New returns a Lock with a plain capacity and no per-kind limits or warnings.
func New(dir string, capacity int) *Lock {
	if capacity < 1 {
		capacity = 1
	}
	return NewWithConfig(dir, Config{Capacity: capacity})
}

// NewWithConfig returns a Lock that applies cfg.
func NewWithConfig(dir string, cfg Config) *Lock {
	if cfg.Capacity < 1 {
		cfg.Capacity = 1
	}
	return &Lock{Dir: dir, Cfg: cfg, Poll: 500 * time.Millisecond, Alive: ProcessAlive, Now: time.Now, Free: FreeGB}
}

// ProcessAlive reports whether pid names a live process.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func newID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// withState runs fn on the state under the guard flock and persists the result.
func (l *Lock) withState(fn func(s *State)) (State, error) {
	if err := os.MkdirAll(l.Dir, 0o755); err != nil {
		return State{}, err
	}
	g, err := os.OpenFile(filepath.Join(l.Dir, "guard"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return State{}, err
	}
	defer g.Close()
	for {
		err = syscall.Flock(int(g.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return State{}, err
	}
	defer syscall.Flock(int(g.Fd()), syscall.LOCK_UN) //nolint:errcheck

	path := filepath.Join(l.Dir, "state.json")
	var s State
	if b, rerr := os.ReadFile(path); rerr == nil {
		if jerr := json.Unmarshal(b, &s); jerr != nil {
			s = State{} // corrupt state: start clean rather than wedge the fleet
		}
	}
	l.prune(&s)
	fn(&s)
	b, err := json.Marshal(s)
	if err != nil {
		return s, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return s, err
	}
	return s, os.Rename(tmp, path)
}

func (l *Lock) prune(s *State) {
	keep := func(in []Entry) []Entry {
		out := in[:0]
		for _, e := range in {
			if l.Alive(e.PID) {
				out = append(out, e)
			}
		}
		return out
	}
	s.Holders = keep(s.Holders)
	s.Queue = keep(s.Queue)
}

func indexOf(es []Entry, id string) int {
	for i, e := range es {
		if e.ID == id {
			return i
		}
	}
	return -1
}

// firstAdmissible returns the queue index of the earliest waiter that may start
// now, or -1. A waiter held back only by its own kind's limit is passed over so
// it cannot block other kinds; it keeps its place and goes first the moment its
// limit and the total have room. A waiter short only of disk room holds back
// every later job that uses disk, so the holders drain and it is never starved.
func (l *Lock) firstAdmissible(s *State) int {
	short := false
	for i, w := range s.Queue {
		if !l.Cfg.Admissible(s.Holders, w.Kind) || short && l.Cfg.UseFor(w.Kind) > 0 {
			continue
		}
		if l.roomBeside(s.Holders, w.Kind) {
			return i
		}
		short = true
	}
	return -1
}

// FreeGB is the smaller free space of the home volume, where build caches go,
// and the working directory's volume.
func FreeGB() (int, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, err
	}
	free := -1
	for _, dir := range []string{home, "."} {
		var st syscall.Statfs_t
		if err := syscall.Statfs(dir, &st); err != nil {
			return 0, fmt.Errorf("cannot read free disk at %s: %w", dir, err)
		}
		if n := int(uint64(st.Bavail) * uint64(st.Bsize) >> 30); free < 0 || n < free {
			free = n
		}
	}
	return free, nil
}

// diskRefusal is the error for a job that would not leave the floor free even
// with nothing else running.
func (l *Lock) diskRefusal(kind string) error {
	use := l.Cfg.UseFor(kind)
	if l.Cfg.MinFreeGB <= 0 || use <= 0 {
		return nil
	}
	free, err := l.Free()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDisk, err)
	}
	if free-use < l.Cfg.MinFreeGB {
		return fmt.Errorf("%w: %s is expected to use %d GB and %d GB is free; %d GB must stay free", ErrDisk, kind, use, free, l.Cfg.MinFreeGB)
	}
	return nil
}

// roomBeside also counts what the running holders are still expected to write,
// so a job that fits alone waits for them instead of being refused.
func (l *Lock) roomBeside(holders []Entry, kind string) bool {
	use := l.Cfg.UseFor(kind)
	if l.Cfg.MinFreeGB <= 0 || use <= 0 {
		return true
	}
	for _, h := range holders {
		use += l.Cfg.UseFor(h.Kind)
	}
	free, err := l.Free()
	return err == nil && free-use >= l.Cfg.MinFreeGB
}

// Acquire waits in FIFO order for a slot. waiterPID is the calling process
// (its death drops the queue place); holderPID is the process whose death
// frees the slot afterwards. timeout <= 0 waits forever. The returned Entry's
// ID is the release token.
func (l *Lock) Acquire(ctx context.Context, kind string, waiterPID, holderPID int, timeout time.Duration) (Entry, error) {
	id := newID()
	start := l.Now()
	var deadline time.Time
	if timeout > 0 {
		deadline = start.Add(timeout)
	}
	var got *Entry
	for {
		if err := l.diskRefusal(kind); err != nil {
			l.dequeue(id)
			return Entry{}, err
		}
		_, err := l.withState(func(s *State) {
			if indexOf(s.Queue, id) < 0 {
				s.Queue = append(s.Queue, Entry{ID: id, Kind: kind, PID: waiterPID, Since: l.Now().Unix()})
			}
			if i := l.firstAdmissible(s); i >= 0 && s.Queue[i].ID == id {
				h := Entry{ID: id, Kind: kind, PID: holderPID, Since: l.Now().Unix()}
				s.Queue = append(s.Queue[:i], s.Queue[i+1:]...)
				s.Holders = append(s.Holders, h)
				got = &h
			}
		})
		if err != nil {
			l.dequeue(id)
			return Entry{}, err
		}
		if got != nil {
			return *got, nil
		}
		if !deadline.IsZero() && !l.Now().Before(deadline) {
			l.dequeue(id)
			return Entry{}, ErrTimeout
		}
		select {
		case <-ctx.Done():
			l.dequeue(id)
			return Entry{}, ctx.Err()
		case <-time.After(l.Poll):
		}
	}
}

func (l *Lock) dequeue(id string) {
	_, _ = l.withState(func(s *State) {
		if i := indexOf(s.Queue, id); i >= 0 {
			s.Queue = append(s.Queue[:i], s.Queue[i+1:]...)
		}
	})
}

// Release frees the holder with the given token. It reports whether one was found.
func (l *Lock) Release(id string) (bool, error) {
	found := false
	_, err := l.withState(func(s *State) {
		if i := indexOf(s.Holders, id); i >= 0 {
			s.Holders = append(s.Holders[:i], s.Holders[i+1:]...)
			found = true
		}
	})
	return found, err
}

// ReleaseByPID frees every holder owned by pid and returns how many it freed.
func (l *Lock) ReleaseByPID(pid int) (int, error) {
	n := 0
	_, err := l.withState(func(s *State) {
		out := s.Holders[:0]
		for _, h := range s.Holders {
			if h.PID == pid {
				n++
				continue
			}
			out = append(out, h)
		}
		s.Holders = out
	})
	return n, err
}

// LongHold is a holder that has been running past its warning age.
type LongHold struct {
	Entry
	Held time.Duration
	Warn time.Duration
}

// IsLong reports whether e has outlived its kind's warning age.
func (l *Lock) IsLong(e Entry) (LongHold, bool) {
	w := l.Cfg.WarnFor(e.Kind)
	held := l.Now().Sub(time.Unix(e.Since, 0))
	return LongHold{Entry: e, Held: held, Warn: w}, w > 0 && held >= w
}

// TakeLongHolds returns the long-held holders whose notice has not gone out yet
// and marks them, so each holder is reported once across every caller. It never
// touches the holder's process.
func (l *Lock) TakeLongHolds() ([]LongHold, error) {
	var out []LongHold
	_, err := l.withState(func(s *State) {
		for i := range s.Holders {
			if lh, long := l.IsLong(s.Holders[i]); long && !s.Holders[i].Notified {
				s.Holders[i].Notified = true
				out = append(out, lh)
			}
		}
	})
	return out, err
}

// Status returns the pruned current state.
func (l *Lock) Status() (State, error) {
	return l.withState(func(*State) {})
}
