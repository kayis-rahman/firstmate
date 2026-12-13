package heavyslot

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestDiskFloorRefusesAloneAndWaitsBesideHolders(t *testing.T) {
	l := NewWithConfig(t.TempDir(), DefaultConfig())
	l.Poll = 5 * time.Millisecond
	free := 17
	l.Free = func() (int, error) { return free, nil }
	me := os.Getpid()
	acquire := func(kind string) (Entry, error) {
		return l.Acquire(context.Background(), kind, me, me, 50*time.Millisecond)
	}
	build, err := acquire("xcodebuild") // 8 GB leaves 9
	if !errors.Is(err, ErrDisk) {
		t.Fatalf("want a disk refusal, got %v", err)
	}
	free = 18
	if build, err = acquire("xcodebuild"); err != nil {
		t.Fatal(err)
	}
	// gradle fits alone (13 left) but not beside the running build (5 left).
	if _, err := acquire("gradle"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("want a wait, got %v", err)
	}
	if _, err := l.Release(build.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := acquire("gradle"); err != nil {
		t.Fatal(err)
	}
	free = 0
	if _, err := acquire("hygiene"); err != nil {
		t.Fatalf("the disk cleanup must never be refused: %v", err)
	}
}

func TestWaiterShortOfDiskIsNotOvertaken(t *testing.T) {
	l := NewWithConfig(t.TempDir(), DefaultConfig())
	l.Poll = 5 * time.Millisecond
	l.Free = func() (int, error) { return 19, nil }
	me := os.Getpid()
	ctx := context.Background()
	holder, err := l.Acquire(ctx, "godot", me, me, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		_, err := l.Acquire(ctx, "xcodebuild", me, me, 10*time.Second)
		got <- err
	}()
	queued(t, l, 1)
	if _, err := l.Acquire(ctx, "godot", me, me, 50*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatalf("a later job must not jump the waiting build, got %v", err)
	}
	if _, err := l.Acquire(ctx, "hygiene", me, me, time.Second); err != nil {
		t.Fatalf("the disk cleanup must still pass: %v", err)
	}
	if _, err := l.Release(holder.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-got; err != nil {
		t.Fatalf("the waiting build never started: %v", err)
	}
}
