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
	"strings"
	"syscall"
	"time"

	"github.com/firstmate/firstmate/internal/heavyslot"
	"github.com/firstmate/firstmate/internal/pathx"
)

const usage = `Usage:
  fm-heavy-slot.sh run <kind> [--timeout D] -- <command> [args...]
  fm-heavy-slot.sh acquire <kind> [--timeout D] [--pid N]
  fm-heavy-slot.sh release [<token> | --pid N]
  fm-heavy-slot.sh status
  fm-heavy-slot.sh overdue
  fm-heavy-slot.sh launcher

One machine-wide queue for heavy jobs (godot, xcodebuild, emulator, gradle,
remotion, ...). Waiters are served first come, first served within the total
capacity and each per-resource limit; a waiter held back only by its own limit
lets other kinds pass. A job whose expected disk use would not leave
min-free-gb (default 10) free is refused with exit 73; one that fits only after
the running jobs finish waits. A holder or waiter whose process died is dropped
automatically.
run     waits, runs the command holding the slot, releases on exit (preferred).
acquire waits, prints a release token; the slot is held until release or until
        --pid (default: the caller's parent process) exits.
overdue prints each holder past its warning age once (then marks it) and never
        stops it; the watcher turns those lines into a check wake.
launcher writes <state dir>/heavy-slot, a stable machine-wide entry for commands
        that cannot know this checkout's path (a no-mistakes test step).
--timeout D  give up after D (e.g. 90s, 45m); exit 75. Default: wait forever.
Policy: config/heavy-slot (docs/configuration.md "Heavy-job pool"); a malformed
file exits 2. Env: FM_HEAVY_SLOT_DIR (state dir), FM_HEAVY_SLOT_CAPACITY
(total capacity, overrides the file), FM_HEAVY_SLOT_MIN_FREE_GB (disk floor,
overrides the file; 0 turns the check off), FM_CONFIG_OVERRIDE / FM_HOME
(config home).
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

func configPath() string {
	if d := os.Getenv("FM_CONFIG_OVERRIDE"); d != "" {
		return filepath.Join(d, heavyslot.ConfigFile)
	}
	home := os.Getenv("FM_HOME")
	if home == "" {
		home = pathx.CodeRoot()
	}
	return filepath.Join(home, "config", heavyslot.ConfigFile)
}

// loadConfig is the policy file plus the capacity env override.
func loadConfig() (heavyslot.Config, error) {
	c, err := heavyslot.LoadConfig(configPath())
	if err != nil {
		return c, err
	}
	if v := os.Getenv("FM_HEAVY_SLOT_CAPACITY"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return c, fmt.Errorf("FM_HEAVY_SLOT_CAPACITY=%q must be a whole number of at least 1", v)
		}
		c.Capacity = n
	}
	if v := os.Getenv("FM_HEAVY_SLOT_MIN_FREE_GB"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return c, fmt.Errorf("FM_HEAVY_SLOT_MIN_FREE_GB=%q must be a whole number of at least 0", v)
		}
		c.MinFreeGB = n
	}
	return c, nil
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
	if cmd == "release" || cmd == "launcher" {
		// These never need the policy, so a broken config cannot trap a holder.
		l := heavyslot.New(stateDir(), 1)
		return runCmd(cmd, o, l)
	}
	cfg, err := loadConfig()
	if err != nil {
		return fail(2, "%v", err)
	}
	return runCmd(cmd, o, heavyslot.NewWithConfig(stateDir(), cfg))
}

func runCmd(cmd string, o opts, l *heavyslot.Lock) int {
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
	case "launcher":
		p, err := writeLauncher(stateDir())
		if err != nil {
			return fail(1, "%v", err)
		}
		fmt.Println(p)
		return 0
	case "overdue":
		long, err := l.TakeLongHolds()
		if err != nil {
			return fail(1, "%v", err)
		}
		for _, h := range long {
			fmt.Printf("%s held %s past %s (pid %d, id %s)\n", h.Kind, h.Held.Round(time.Second), h.Warn, h.PID, h.ID)
		}
		return 0
	case "status":
		s, err := l.Status()
		if err != nil {
			return fail(1, "%v", err)
		}
		now := time.Now().Unix()
		fmt.Printf("capacity=%d holders=%d waiting=%d\n", l.Cfg.Capacity, len(s.Holders), len(s.Queue))
		if free, err := l.Free(); err == nil {
			fmt.Printf("disk free=%dGB keep=%dGB\n", free, l.Cfg.MinFreeGB)
		}
		for _, lim := range l.Cfg.Limits {
			fmt.Printf("limit %s=%d/%d kinds=%s\n", lim.Name, lim.Used(s.Holders), lim.Max, strings.Join(lim.Kinds, ","))
		}
		for _, h := range s.Holders {
			fmt.Printf("holder id=%s kind=%s pid=%d held=%ds", h.ID, h.Kind, h.PID, now-h.Since)
			if lh, long := l.IsLong(h); long {
				fmt.Printf(" LONG warn=%ds", int64(lh.Warn.Seconds()))
			}
			fmt.Println()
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

// writeLauncher installs <dir>/heavy-slot, a script that runs this checkout's
// fm-heavy-slot.sh with FM_HOME defaulted to the installing home, so a command
// started by something without that environment still reaches the same pool and
// config. Run it from the primary home, never from a disposable worktree.
func writeLauncher(dir string) (string, error) {
	root := pathx.CodeRoot()
	home := os.Getenv("FM_HOME")
	if home == "" {
		home = root
	}
	entry := filepath.Join(root, "bin", "fm-heavy-slot.sh")
	if _, err := os.Stat(entry); err != nil {
		return "", fmt.Errorf("no fm-heavy-slot.sh at %s: %w", entry, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	body := "#!/bin/sh\n# Generated by fm-heavy-slot.sh launcher; rerun it after moving the checkout.\n" +
		": \"${FM_HOME:=" + q(home) + "}\"\nexport FM_HOME\nexec " + q(entry) + " \"$@\"\n"
	p := filepath.Join(dir, "heavy-slot")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(body), 0o755); err != nil {
		return "", err
	}
	return p, os.Rename(tmp, p)
}

func acquireFail(err error) int {
	if errors.Is(err, heavyslot.ErrTimeout) {
		return fail(75, "%v", err)
	}
	if errors.Is(err, heavyslot.ErrDisk) {
		return fail(73, "%v", err)
	}
	if errors.Is(err, context.Canceled) {
		return fail(130, "interrupted while waiting")
	}
	return fail(1, "%v", err)
}
