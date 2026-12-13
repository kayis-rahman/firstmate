package heavyslot

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

func newLock(t *testing.T) *Lock {
	l := New(t.TempDir(), 1)
	l.Poll = 5 * time.Millisecond
	return l
}

func sleeper(t *testing.T) *exec.Cmd {
	c := exec.Command("sleep", "60")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	return c
}

func TestAcquireServesWaitersInFIFOOrder(t *testing.T) {
	l := newLock(t)
	me := os.Getpid()
	first, err := l.Acquire(context.Background(), "godot", me, me, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var order []string
	var wg sync.WaitGroup
	for _, k := range []string{"a", "b", "c"} {
		wg.Add(1)
		go func(k string) {
			defer wg.Done()
			e, err := l.Acquire(context.Background(), k, me, me, 10*time.Second)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			order = append(order, k)
			mu.Unlock()
			if _, err := l.Release(e.ID); err != nil {
				t.Error(err)
			}
		}(k)
		// Wait until this waiter is enqueued before starting the next.
		deadline := time.Now().Add(5 * time.Second)
		for {
			s, _ := l.Status()
			if len(s.Queue) > 0 && s.Queue[len(s.Queue)-1].Kind == k {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiter %s never queued", k)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	if _, err := l.Release(first.ID); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if got := order; len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("service order = %v, want [a b c]", got)
	}
}

func TestDeadHolderReleasesSlot(t *testing.T) {
	l := newLock(t)
	holder := sleeper(t)
	if _, err := l.Acquire(context.Background(), "xcodebuild", os.Getpid(), holder.Process.Pid, time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Acquire(context.Background(), "godot", os.Getpid(), os.Getpid(), 50*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatalf("live holder must block, got %v", err)
	}
	_ = holder.Process.Kill()
	_ = holder.Wait()
	if _, err := l.Acquire(context.Background(), "godot", os.Getpid(), os.Getpid(), 2*time.Second); err != nil {
		t.Fatalf("dead holder must free the slot: %v", err)
	}
}

func TestDeadWaiterDoesNotBlockQueue(t *testing.T) {
	l := newLock(t)
	me := os.Getpid()
	h, _ := l.Acquire(context.Background(), "a", me, me, time.Second)
	dead := sleeper(t)
	// Plant a waiter whose process then dies, ahead of a live one.
	_, _ = l.withState(func(s *State) {
		s.Queue = append(s.Queue, Entry{ID: "ghost", Kind: "ghost", PID: dead.Process.Pid, Since: time.Now().Unix()})
	})
	_ = dead.Process.Kill()
	_ = dead.Wait()
	done := make(chan error, 1)
	go func() { _, err := l.Acquire(context.Background(), "b", me, me, 5*time.Second); done <- err }()
	time.Sleep(30 * time.Millisecond)
	_, _ = l.Release(h.ID)
	if err := <-done; err != nil {
		t.Fatalf("live waiter stuck behind dead one: %v", err)
	}
}

func TestTimeoutLeavesQueue(t *testing.T) {
	l := newLock(t)
	me := os.Getpid()
	_, _ = l.Acquire(context.Background(), "a", me, me, time.Second)
	if _, err := l.Acquire(context.Background(), "b", me, me, 30*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatal(err)
	}
	if s, _ := l.Status(); len(s.Queue) != 0 {
		t.Fatalf("timed-out waiter still queued: %+v", s.Queue)
	}
}

func TestConcurrentAcquireNeverExceedsCapacity(t *testing.T) {
	for _, capacity := range []int{1, 2} {
		l := New(t.TempDir(), capacity)
		l.Poll = 2 * time.Millisecond
		me := os.Getpid()
		var mu sync.Mutex
		inside, peak, total := 0, 0, 0
		var wg sync.WaitGroup
		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				e, err := l.Acquire(context.Background(), "job", me, me, 30*time.Second)
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				inside++
				total++
				if inside > peak {
					peak = inside
				}
				mu.Unlock()
				time.Sleep(3 * time.Millisecond)
				mu.Lock()
				inside--
				mu.Unlock()
				_, _ = l.Release(e.ID)
			}()
		}
		wg.Wait()
		if total != 12 || peak > capacity {
			t.Fatalf("capacity %d: total=%d peak=%d", capacity, total, peak)
		}
	}
}

func TestReleaseByPID(t *testing.T) {
	l := newLock(t)
	me := os.Getpid()
	_, _ = l.Acquire(context.Background(), "a", me, me, time.Second)
	n, err := l.ReleaseByPID(me)
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if s, _ := l.Status(); len(s.Holders) != 0 {
		t.Fatal("holder remains")
	}
}

// holdWith starts waiter goroutines and waits until each is queued.
func queued(t *testing.T, l *Lock, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s, _ := l.Status()
		if len(s.Queue) == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("queue never reached %d: %+v", n, s.Queue)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func cappedLock(t *testing.T) *Lock {
	cfg := DefaultConfig()
	cfg.MinFreeGB = 0
	l := NewWithConfig(t.TempDir(), cfg)
	l.Poll = 5 * time.Millisecond
	return l
}

func TestKindCapLetsOtherKindsPassAndKeepsPlace(t *testing.T) {
	l := cappedLock(t)
	me := os.Getpid()
	ctx := context.Background()
	sim1, err := l.Acquire(ctx, "xcodebuild", me, me, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 4)
	go func() {
		e, err := l.Acquire(ctx, "xctest", me, me, 10*time.Second)
		if err != nil {
			t.Error(err)
			return
		}
		got <- "xctest"
		_, _ = l.Release(e.ID)
	}()
	queued(t, l, 1)
	// Behind the blocked simulator waiter: a game test and an Android build pass it.
	for _, k := range []string{"godot", "gradle"} {
		e, err := l.Acquire(ctx, k, me, me, time.Second)
		if err != nil {
			t.Fatalf("%s must run beside the simulator job: %v", k, err)
		}
		defer l.Release(e.ID) //nolint:errcheck
	}
	select {
	case k := <-got:
		t.Fatalf("%s started while the simulator was held", k)
	case <-time.After(50 * time.Millisecond):
	}
	if _, err := l.Release(sim1.ID); err != nil {
		t.Fatal(err)
	}
	// Total is full (godot, gradle) minus nothing: sim1 left, so the simulator waiter has room now.
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("the waiter held back only by its kind cap was starved")
	}
}

func TestEarlierWaiterGoesFirstWhenBothFit(t *testing.T) {
	l := cappedLock(t)
	l.Cfg.Capacity = 1
	me := os.Getpid()
	ctx := context.Background()
	first, _ := l.Acquire(ctx, "godot", me, me, time.Second)
	order := make(chan string, 2)
	for _, k := range []string{"gradle", "godot"} {
		go func(k string) {
			e, err := l.Acquire(ctx, k, me, me, 10*time.Second)
			if err != nil {
				t.Error(err)
				return
			}
			order <- k
			time.Sleep(20 * time.Millisecond)
			_, _ = l.Release(e.ID)
		}(k)
		n := 1
		if k == "godot" {
			n = 2
		}
		queued(t, l, n)
	}
	_, _ = l.Release(first.ID)
	if a, b := <-order, <-order; a != "gradle" || b != "godot" {
		t.Fatalf("order = %s,%s want gradle,godot", a, b)
	}
}

func TestSimulatorWaiterNeverExceedsItsCap(t *testing.T) {
	l := cappedLock(t)
	l.Poll = 2 * time.Millisecond
	me := os.Getpid()
	var mu sync.Mutex
	sims, peak := 0, 0
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		kind := []string{"xcodebuild", "godot", "xctest", "gradle"}[i%4]
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, err := l.Acquire(context.Background(), kind, me, me, 30*time.Second)
			if err != nil {
				t.Error(err)
				return
			}
			isSim := kind == "xcodebuild" || kind == "xctest"
			mu.Lock()
			if isSim {
				sims++
			}
			if sims > peak {
				peak = sims
			}
			mu.Unlock()
			time.Sleep(3 * time.Millisecond)
			mu.Lock()
			if isSim {
				sims--
			}
			mu.Unlock()
			_, _ = l.Release(e.ID)
		}()
	}
	wg.Wait()
	if peak != 1 {
		t.Fatalf("peak simulator jobs = %d, want exactly 1", peak)
	}
}

func TestLongHoldIsReportedOnceAndNeverKilled(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MinFreeGB = 0
	cfg.WarnDefault = 10 * time.Minute
	cfg.WarnByKind["gradle"] = time.Minute
	l := NewWithConfig(t.TempDir(), cfg)
	now := time.Now()
	l.Now = func() time.Time { return now }
	me := os.Getpid()
	godot, _ := l.Acquire(context.Background(), "godot", me, me, time.Second)
	gradle, _ := l.Acquire(context.Background(), "gradle", me, me, time.Second)
	if got, _ := l.TakeLongHolds(); len(got) != 0 {
		t.Fatalf("fresh holders reported: %+v", got)
	}
	now = now.Add(2 * time.Minute)
	got, _ := l.TakeLongHolds()
	if len(got) != 1 || got[0].ID != gradle.ID || got[0].Held.Truncate(time.Second) != 2*time.Minute || got[0].Warn != time.Minute {
		t.Fatalf("want only the gradle holder past its own 1m age, got %+v", got)
	}
	if again, _ := l.TakeLongHolds(); len(again) != 0 {
		t.Fatalf("holder reported twice: %+v", again)
	}
	now = now.Add(10 * time.Minute)
	got, _ = l.TakeLongHolds()
	if len(got) != 1 || got[0].ID != godot.ID {
		t.Fatalf("godot must be reported once at its default age, got %+v", got)
	}
	if s, _ := l.Status(); len(s.Holders) != 2 {
		t.Fatalf("a long holder must keep its slot: %+v", s.Holders)
	}
	if _, long := l.IsLong(godot); !long {
		t.Fatal("status must still flag the long holder")
	}
}

func TestWarnOffNeverReports(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MinFreeGB = 0
	cfg.WarnByKind["godot"] = 0
	l := NewWithConfig(t.TempDir(), cfg)
	now := time.Now()
	l.Now = func() time.Time { return now }
	me := os.Getpid()
	_, _ = l.Acquire(context.Background(), "godot", me, me, time.Second)
	now = now.Add(72 * time.Hour)
	if got, _ := l.TakeLongHolds(); len(got) != 0 {
		t.Fatalf("warn off still reported: %+v", got)
	}
}
