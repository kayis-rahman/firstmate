// Command fm-heavy-slot is the fleet's shared heavy-job slot lock; see
// bin/fm-heavy-slot.sh for usage.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/firstmate/firstmate/internal/heavyslot"
)

const usage = `Usage:
  fm-heavy-slot.sh run <kind> [--timeout D] -- <command> [args...]
  fm-heavy-slot.sh acquire <kind> [--timeout D] [--pid N]
  fm-heavy-slot.sh release [<token> | --pid N]
  fm-heavy-slot.sh status

One machine-wide queue for heavy jobs (godot, xcodebuild, emulator, gradle,
remotion, ...). Waiters are served first come, first served. A holder or waiter
whose process died is dropped automatically.
run     waits, runs the command holding the slot, releases on exit (preferred).
acquire waits, prints a release token; the slot is held until release or until
        --pid (default: the caller's parent process) exits.
--timeout D  give up after D (e.g. 90s, 45m); exit 75. Default: wait forever.
Env: FM_HEAVY_SLOT_DIR (state dir), FM_HEAVY_SLOT_CAPACITY (default 1).
`

func stateDir() string {
	if d := os.Getenv("FM_HEAVY_SLOT_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	return filepath.Join(home, ".cache", "firstmate", "heavy-slot")
}

func capacity() int {
	if n, err := strconv.Atoi(os.Getenv("FM_HEAVY_SLOT_CAPACITY")); err == nil && n > 0 {
		return n
	}
	return 1
}

func fail(code int, format string, a ...any) int {
	fmt.Fprintf(os.Stderr, "fm-heavy-slot: "+format+"\n", a...)
	return code
}

type opts struct {
	timeout time.Duration
	pid     int
	rest    []string
	args    []string
}

// parse splits flags from positionals; everything after "--" lands in rest.
func parse(argv []string) (opts, error) {
	var o opts
	for i := 0; i < len(argv); i++ {
		switch a := argv[i]; a {
		case "--":
			o.rest = argv[i+1:]
			return o, nil
		case "--timeout", "--pid":
			if i+1 >= len(argv) {
				return o, fmt.Errorf("%s needs a value", a)
			}
			i++
			if a == "--timeout" {
				d, err := time.ParseDuration(argv[i])
				if err != nil || d <= 0 {
					return o, fmt.Errorf("bad --timeout %q", argv[i])
				}
				o.timeout = d
			} else {
				n, err := strconv.Atoi(argv[i])
				if err != nil || n <= 0 {
					return o, fmt.Errorf("bad --pid %q", argv[i])
				}
				o.pid = n
			}
		default:
			o.args = append(o.args, a)
		}
	}
	return o, nil
}

func main() { os.Exit(run(os.Args[1:])) }

func run(argv []string) int {
	if len(argv) == 0 || argv[0] == "-h" || argv[0] == "--help" {
		fmt.Print(usage)
		if len(argv) == 0 {
			return 2
		}
		return 0
	}
	cmd := argv[0]
	o, err := parse(argv[1:])
	if err != nil {
		return fail(2, "%v", err)
	}
	l := heavyslot.New(stateDir(), capacity())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cmd {
	case "acquire":
		if len(o.args) != 1 {
			return fail(2, "acquire needs exactly one <kind>")
		}
		holder := o.pid
		if holder == 0 {
			holder = os.Getppid()
		}
		e, err := l.Acquire(ctx, o.args[0], os.Getpid(), holder, o.timeout)
		if err != nil {
			return acquireFail(err)
		}
		fmt.Println(e.ID)
		return 0
	case "release":
		if o.pid != 0 {
			n, err := l.ReleaseByPID(o.pid)
			if err != nil {
				return fail(1, "%v", err)
			}
			fmt.Printf("released %d\n", n)
			return 0
		}
		if len(o.args) == 1 {
			ok, err := l.Release(o.args[0])
			if err != nil {
				return fail(1, "%v", err)
			}
			if !ok {
				return fail(1, "no holder with token %s (already released or holder exited)", o.args[0])
			}
			fmt.Println("released 1")
			return 0
		}
		n, err := l.ReleaseByPID(os.Getppid())
		if err != nil {
			return fail(1, "%v", err)
		}
		fmt.Printf("released %d\n", n)
		return 0
	case "status":
		s, err := l.Status()
		if err != nil {
			return fail(1, "%v", err)
		}
		now := time.Now().Unix()
		fmt.Printf("capacity=%d holders=%d waiting=%d\n", l.Capacity, len(s.Holders), len(s.Queue))
		for _, h := range s.Holders {
			fmt.Printf("holder id=%s kind=%s pid=%d held=%ds\n", h.ID, h.Kind, h.PID, now-h.Since)
		}
		for i, w := range s.Queue {
			fmt.Printf("waiter pos=%d id=%s kind=%s pid=%d waiting=%ds\n", i+1, w.ID, w.Kind, w.PID, now-w.Since)
		}
		return 0
	case "run":
		if len(o.args) != 1 || len(o.rest) == 0 {
			return fail(2, "run needs <kind> -- <command>")
		}
		e, err := l.Acquire(ctx, o.args[0], os.Getpid(), os.Getpid(), o.timeout)
		if err != nil {
			return acquireFail(err)
		}
		defer l.Release(e.ID) //nolint:errcheck
		c := exec.Command(o.rest[0], o.rest[1:]...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Start(); err != nil {
			l.Release(e.ID) //nolint:errcheck
			return fail(127, "cannot start %s: %v", o.rest[0], err)
		}
		go func() {
			<-ctx.Done()
			_ = c.Process.Signal(syscall.SIGTERM)
		}()
		werr := c.Wait()
		var ee *exec.ExitError
		if errors.As(werr, &ee) {
			if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				return 128 + int(ws.Signal())
			}
			return ee.ExitCode()
		}
		return 0
	}
	return fail(2, "unknown command %q\n%s", cmd, usage)
}

func acquireFail(err error) int {
	if errors.Is(err, heavyslot.ErrTimeout) {
		return fail(75, "%v", err)
	}
	if errors.Is(err, context.Canceled) {
		return fail(130, "interrupted while waiting")
	}
	return fail(1, "%v", err)
}
