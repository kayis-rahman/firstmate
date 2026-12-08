// Package colabgpu runs one model job on a rented Colab GPU through the official
// colab CLI and guarantees the runtime is released: at once on any failure or
// interruption, and otherwise after a short idle window by a detached reaper.
// The CLI keeps its own sign-in; this package never reads or prints it.
package colabgpu

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed notebooks/*.ipynb
var notebooks embed.FS

// Prefix marks the runtimes this tool owns; it never stops any other.
const Prefix = "fmgpu-"

// DefaultIdle is how long a finished job's runtime stays warm for the next one.
const DefaultIdle = 5 * time.Minute

const stopTimeout = 2 * time.Minute

// Tool drives the colab CLI. StateDir is per user, not per project, because the
// Colab account and its compute units are shared by every caller.
type Tool struct {
	Colab    string // colab executable
	StateDir string // lock, per-runtime last-used stamps, reaper log
	Self     string // this executable, started again as the reaper
	Idle     time.Duration
	Log      io.Writer
}

// Session is one runtime reported by "colab sessions".
type Session struct{ Name, GPU string }

// File is a local file copied to or from the runtime.
type File struct{ Local, Remote string }

// Job is one model run.
type Job struct {
	Notebook string   // embedded notebook name without extension
	GPUs     []string // acceptable accelerators, tried in order
	Inputs   []File
	Output   File
	Reuse    bool // run on a warm runtime if one is up
	Stop     bool // release the runtime as soon as the job ends
}

var (
	reToken   = regexp.MustCompile(`(?i)((?:token|authorization)["']?[=:]\s*(?:bearer\s+)?)[^&"'\s]+`)
	reSession = regexp.MustCompile(`(?m)^\[([^\]]+)\][^|\n]*\|\s*Hardware:\s*(\w+)`)
	reBalance = regexp.MustCompile(`balance:\s*([0-9.]+)`)
	reRate    = regexp.MustCompile(`rate:\s*([0-9.]+)`)
)

func redact(s string) string { return reToken.ReplaceAllString(s, "${1}[redacted]") }

// scrubbed redacts the proxy token the CLI sometimes echoes in errors.
type scrubbed struct{ w io.Writer }

func (s scrubbed) Write(p []byte) (int, error) {
	if _, err := io.WriteString(s.w, redact(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (t *Tool) logf(format string, args ...any) {
	fmt.Fprintf(t.Log, "fm-colab-gpu: "+format+"\n", args...)
}

// colab runs one CLI command and returns its output; with stream it is also
// copied to the log as it arrives.
func (t *Tool) colab(ctx context.Context, stream bool, args ...string) (string, error) {
	var out strings.Builder
	cmd := exec.CommandContext(ctx, t.Colab, args...)
	var w io.Writer = &out
	if stream {
		w = io.MultiWriter(&out, scrubbed{t.Log})
	}
	cmd.Stdout, cmd.Stderr = w, w
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Run(); err != nil {
		if stream { // already on screen
			return out.String(), fmt.Errorf("colab %s: %w", args[0], err)
		}
		tail := redact(strings.TrimSpace(out.String()))
		if len(tail) > 2000 {
			tail = tail[len(tail)-2000:]
		}
		return out.String(), fmt.Errorf("colab %s: %w: %s", args[0], err, tail)
	}
	return out.String(), nil
}

// Sessions lists every runtime on the account, owned or not.
func (t *Tool) Sessions(ctx context.Context) ([]Session, error) {
	out, err := t.colab(ctx, false, "sessions")
	if err != nil {
		return nil, err
	}
	var list []Session
	for _, m := range reSession.FindAllStringSubmatch(out, -1) {
		list = append(list, Session{Name: m[1], GPU: strings.ToUpper(m[2])})
	}
	return list, nil
}

// usage returns the unit balance and hourly burn rate, -1 when unreadable.
func (t *Tool) usage(ctx context.Context) (balance, rate float64) {
	out, err := t.colab(ctx, false, "usage")
	if err != nil {
		t.logf("could not read compute units: %v", err)
		return -1, -1
	}
	num := func(re *regexp.Regexp) float64 {
		if m := re.FindStringSubmatch(out); m != nil {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				return v
			}
		}
		return -1
	}
	return num(reBalance), num(reRate)
}

// lock takes the single per-user job lock, waiting up to wait for it.
func (t *Tool) lock(wait time.Duration) (func(), error) {
	if err := os.MkdirAll(t.StateDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(t.StateDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			return func() { _ = f.Close() }, nil
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, errors.New("another fm-colab-gpu job is running; wait for it to finish")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (t *Tool) stamp(name string) string { return filepath.Join(t.StateDir, name+".used") }

func (t *Tool) touch(name string) error { return os.WriteFile(t.stamp(name), nil, 0o600) }

// idleFor reports how long the runtime has been unused, in wall-clock time so
// time the Mac spent asleep counts. ok is false once the runtime was stopped.
func (t *Tool) idleFor(name string) (d time.Duration, ok bool) {
	info, err := os.Stat(t.stamp(name))
	if err != nil {
		return 0, !errors.Is(err, os.ErrNotExist)
	}
	return time.Now().Round(0).Sub(info.ModTime()), true
}

// stop releases one runtime. It runs even after the caller was interrupted.
func (t *Tool) stop(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
	defer cancel()
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		var out string
		out, err = t.colab(ctx, false, "stop", "-s", name)
		if err == nil || strings.Contains(out, "not found") {
			_ = os.Remove(t.stamp(name))
			t.logf("runtime %s is stopped", name)
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("could not stop %s - run 'fm-colab-gpu.sh sweep' until it is gone: %w", name, err)
}

// startReaper detaches the idle timer so it outlives this process, even if this
// process is killed.
func (t *Tool) startReaper(name string) error {
	logFile, err := os.OpenFile(filepath.Join(t.StateDir, "reaper.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	cmd := exec.Command(t.Self, "reap", "--session", name, "--idle", t.Idle.String())
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// Reap stops the named runtime once no job holds the lock and it has been unused
// for t.Idle. A failed stop is retried until it succeeds.
func (t *Tool) Reap(name string) error {
	poll := min(max(t.Idle/20, 50*time.Millisecond), 10*time.Second)
	for ; ; time.Sleep(poll) {
		idle, up := t.idleFor(name)
		if !up {
			return nil
		}
		if idle < t.Idle {
			continue
		}
		unlock, err := t.lock(0)
		if err != nil {
			continue // a job is running
		}
		// Re-read under the lock: a job may have just finished.
		if idle, up = t.idleFor(name); up && idle >= t.Idle {
			t.logf("%s %s idle for %s", time.Now().Format(time.RFC3339), name, t.Idle)
			if err := t.stop(name); err != nil {
				t.logf("%v", err)
			}
		}
		unlock()
	}
}

// Sweep lists the account's runtimes and stops the ones this tool owns.
func (t *Tool) Sweep(ctx context.Context, force bool) error {
	if unlock, err := t.lock(0); err == nil {
		defer unlock()
	} else if !force {
		return fmt.Errorf("%w (or pass --force to stop its runtime anyway)", err)
	}
	list, err := t.Sessions(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, s := range list {
		if !strings.HasPrefix(s.Name, Prefix) {
			t.logf("left alone (not started by this tool): %s on %s", s.Name, s.GPU)
			continue
		}
		t.logf("leftover runtime %s on %s", s.Name, s.GPU)
		errs = append(errs, t.stop(s.Name))
	}
	if len(list) == 0 {
		t.logf("no runtimes are up")
	}
	balance, rate := t.usage(ctx)
	t.logf("compute units: %.2f left, %.2f/hr in use", balance, rate)
	return errors.Join(errs...)
}

// acquire returns a runtime for job: a warm one when asked to reuse, else new.
func (t *Tool) acquire(ctx context.Context, job Job) (Session, bool, error) {
	list, err := t.Sessions(ctx)
	if err != nil {
		return Session{}, false, err
	}
	for _, s := range list {
		if !strings.HasPrefix(s.Name, Prefix) {
			continue
		}
		if !job.Reuse {
			return Session{}, false, fmt.Errorf("runtime %s (%s) is already up; pass --reuse to run on it, or 'fm-colab-gpu.sh sweep' to stop it", s.Name, s.GPU)
		}
		if slices.Contains(job.GPUs, s.GPU) {
			t.logf("reusing warm runtime %s (%s)", s.Name, s.GPU)
			return s, true, t.touch(s.Name)
		}
		t.logf("warm runtime %s is a %s, this job needs %s", s.Name, s.GPU, strings.Join(job.GPUs, " or "))
		if err := t.stop(s.Name); err != nil {
			return Session{}, false, err
		}
	}
	var errs []error
	for _, gpu := range job.GPUs {
		s := Session{Name: fmt.Sprintf("%s%s-%d", Prefix, strings.ToLower(gpu), time.Now().Unix()), GPU: gpu}
		if err := t.touch(s.Name); err != nil {
			return Session{}, false, err
		}
		t.logf("starting a %s runtime", gpu)
		args := []string{"new", "-s", s.Name, "--gpu", gpu}
		if gpu == "T4" {
			args = append(args, "--high-mem") // 12 GB of RAM is too little for meshing
		}
		if _, err := t.colab(ctx, false, args...); err != nil {
			// A failed or interrupted "new" may still have created it.
			t.logf("could not start a %s runtime", gpu)
			errs = append(errs, err, t.stop(s.Name))
			if ctx.Err() != nil {
				break
			}
			continue
		}
		return s, false, nil
	}
	return Session{}, false, errors.Join(errs...)
}

// Run executes job and releases the runtime unless it is left warm on success.
func (t *Tool) Run(ctx context.Context, job Job) (err error) {
	for _, in := range job.Inputs {
		if info, serr := os.Stat(in.Local); serr != nil || info.IsDir() {
			return fmt.Errorf("input %s is not a readable file", in.Local)
		}
	}
	if err := os.MkdirAll(filepath.Dir(job.Output.Local), 0o755); err != nil {
		return err
	}
	raw, err := notebooks.ReadFile("notebooks/" + job.Notebook + ".ipynb")
	if err != nil {
		return err
	}
	// The CLI writes the executed notebook next to this copy.
	work, err := os.MkdirTemp("", "fm-colab-gpu-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	notebook := filepath.Join(work, job.Notebook+".ipynb")
	if err := os.WriteFile(notebook, raw, 0o600); err != nil {
		return err
	}
	unlock, err := t.lock(15 * time.Second)
	if err != nil {
		return err
	}
	defer unlock()

	before, _ := t.usage(ctx)
	started := time.Now()
	s, reused, err := t.acquire(ctx, job)
	if err != nil {
		return err
	}
	var rate float64
	defer func() {
		keep := err == nil && !job.Stop
		if keep {
			if terr := t.touch(s.Name); terr != nil {
				keep, err = false, terr
			}
		}
		if keep {
			t.logf("%s left warm; it stops after %s idle ('fm-colab-gpu.sh sweep' stops it now)", s.Name, t.Idle)
		} else {
			err = errors.Join(err, t.stop(s.Name))
		}
		uctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
		defer cancel()
		after, _ := t.usage(uctx)
		minutes := time.Since(started).Minutes()
		t.logf("compute units before %.2f, after %.2f (Colab posts charges late)", before, after)
		if rate > 0 {
			t.logf("run cost about %.2f units: %.1f min on %s at %.2f/hr", rate*minutes/60, minutes, s.GPU, rate)
		}
	}()
	if !reused {
		if err := t.startReaper(s.Name); err != nil {
			return fmt.Errorf("start idle timer: %w", err)
		}
	}
	_, rate = t.usage(ctx)
	ready := time.Now()
	t.logf("%s ready on %s in %.0fs", s.Name, s.GPU, ready.Sub(started).Seconds())

	for _, in := range job.Inputs {
		if _, err := t.colab(ctx, false, "upload", "-s", s.Name, in.Local, in.Remote); err != nil {
			return err
		}
	}
	// --timeout 0: model downloads are silent for minutes; ctx bounds the job.
	if _, err := t.colab(ctx, true, "exec", "-s", s.Name, "-f", notebook, "--timeout", "0"); err != nil {
		return errors.Join(err, ctx.Err())
	}
	t.logf("model finished after %.0fs", time.Since(ready).Seconds())
	part := job.Output.Local + ".part"
	defer os.Remove(part)
	if _, err := t.colab(ctx, false, "download", "-s", s.Name, job.Output.Remote, part); err != nil {
		return err
	}
	if err := os.Rename(part, job.Output.Local); err != nil {
		return err
	}
	t.logf("wrote %s", job.Output.Local)
	return nil
}
