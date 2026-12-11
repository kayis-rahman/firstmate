package hygiene

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ---- disk pressure and the heavy-slot quiet window ----

// level is how short of room the internal volume is when the cleanup routines
// start: under the spawn floor (deep), under the alarm (low), or neither.
type level int

const (
	levelOK level = iota
	levelLow
	levelDeep
)

func (l level) String() string { return [...]string{"ok", "low", "deep"}[l] }

// deepIdleMin is the recent-change window DerivedData folders get under deep
// pressure, in place of scratch-idle-minutes.
const deepIdleMin = 30

func (e *env) freeOf(mount string) (int64, bool) {
	if e.freeFn != nil {
		return e.freeFn(mount)
	}
	return freeBytes(mount)
}

// assess reads the internal volume once and fixes the sweep's pressure level.
// The alarm is the internal threshold (derived from the spawn floor plus the
// kept minimum unless config/disk-thresholds pins it); the floor is min-disk-gb
// from config/lane-capacity, below which no new worker starts.
func (e *env) assess() {
	e.level = levelOK
	free, ok := e.freeOf(internalVolume)
	if !ok {
		fmt.Fprintf(e.out, "pressure: %s free space unknown, no deeper cleanup\n", internalVolume)
		return
	}
	alarm := e.ladder.alarm
	for _, t := range e.thresholds {
		if t.Mount == internalVolume {
			alarm = t.GB
			break
		}
	}
	switch {
	case free < e.ladder.floor*gb:
		e.level = levelDeep
	case free < alarm*gb:
		e.level = levelLow
	}
	fmt.Fprintf(e.out, "pressure: %s free=%s alarm=%dGB floor=%dGB level=%s\n", internalVolume, human(free), alarm, e.ladder.floor, e.level)
}

// idleWindow is how recently a build folder may have changed and still count as
// in use: scratch-idle-minutes, tightened under deep pressure.
func (e *env) idleWindow() time.Duration {
	m := e.settings.ScratchIdleMin
	if e.level == levelDeep && m > deepIdleMin {
		m = deepIdleMin
	}
	return time.Duration(m) * time.Minute
}

const heavyKind = "hygiene"

// quietWindow queues for the fleet's heavy-job slot (bin/fm-heavy-slot.sh) when
// the disk is under its alarm, so the build-cache steps run while no queued
// build does. ok is false when the slot stayed busy for the whole wait: those
// steps are then skipped, never waited on forever. release must always be
// called. With room to spare nothing is queued.
func (e *env) quietWindow() (ok bool, release func()) {
	release = func() {}
	if e.level == levelOK {
		return true, release
	}
	wait := e.settings.HeavySlotWaitMin
	script := filepath.Join(e.root, "bin", "fm-heavy-slot.sh")
	switch {
	case wait <= 0:
		fmt.Fprintln(e.out, "heavy slot: not queued (heavy-slot-wait-minutes is 0)")
		return true, release
	case e.root == "" || !exists(script):
		fmt.Fprintln(e.out, "heavy slot: not queued (bin/fm-heavy-slot.sh not found)")
		return true, release
	case !e.yes:
		fmt.Fprintf(e.out, "heavy slot: would queue for it (up to %d min) before the build-cache steps\n", wait)
		return true, release
	}
	start := time.Now()
	out, err := run(time.Duration(wait+5)*time.Minute, "/", script, "acquire", heavyKind,
		"--timeout", fmt.Sprintf("%dm", wait), "--pid", fmt.Sprint(os.Getpid()))
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 75 {
			fmt.Fprintf(e.out, "skip build-cache cleanup: the heavy slot stayed busy for %d min\n", wait)
		} else {
			fmt.Fprintf(e.out, "skip build-cache cleanup: could not queue for the heavy slot: %s\n", outcome(out, err))
		}
		return false, release
	}
	token := outcome(out, nil)
	fmt.Fprintf(e.out, "heavy slot: acquired after %s\n", time.Since(start).Round(time.Second))
	return true, func() {
		if out, err := run(time.Minute, "/", script, "release", token); err != nil {
			fmt.Fprintf(e.out, "heavy slot: release failed (it frees when this run exits): %s\n", outcome(out, err))
		}
	}
}

// outcome is the last non-empty line of tool output, else the error text.
func outcome(out string, err error) string {
	l := lines(out)
	if len(l) > 0 {
		return strings.TrimSpace(l[len(l)-1])
	}
	if err != nil {
		return err.Error()
	}
	return ""
}
