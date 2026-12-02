// Package discordpump lets the background Discord loops use firstmate's inbox
// without reaching the firstmate home. The loops live in a private directory and
// call a stand-in bin/fm-inbox.sh there, which leaves a request file; a pump
// started from the captain's session runs the real wrapper and leaves the answer.
// See docs/discord-relay.md.
package discordpump

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/firstmate/firstmate/internal/discordrelay"
)

const (
	askPoll   = 50 * time.Millisecond
	servePoll = 200 * time.Millisecond
	staleAge  = time.Minute
)

// syncEvery is how often a pump refreshes Dir and looks for its own new build;
// feedEvery is how often it passes new status records to the relay.
var (
	syncEvery = 30 * time.Second
	feedEvery = 5 * time.Second
)

// ErrReplaced means the pump's own executable changed and it should re-exec.
var ErrReplaced = errors.New("pump executable replaced")

// Paths names the three places a pump works with. Root and Home may be one
// directory; Dir is the private home the background loops run from.
type Paths struct {
	Root string // code root: bin/fm-inbox.sh and the built binaries
	Home string // firstmate operational home
	Dir  string // private home outside the protected folder
}

type request struct {
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
}

// Response is the real wrapper's exit code and standard output.
type Response struct {
	Code   int    `json:"code"`
	Stdout []byte `json:"stdout"`
}

func ipc(dir string, elem ...string) string {
	return filepath.Join(append([]string{dir, "pump"}, elem...)...)
}

// LogPath is where a detached pump writes.
func LogPath(dir string) string { return ipc(dir, "pump.log") }

var digits = regexp.MustCompile(`^[0-9]+$`)

// A Discord message id, or the relay's notice about a note whose reply is unsent.
var requestID = regexp.MustCompile(`^discord-([0-9]+|unsent-[0-9]+-[A-Za-z0-9]+)$`)

// allowed limits the pump to the calls the Discord loops make: capturing one
// Discord message (or reporting an unsent reply) and reading receipts. Nothing else crosses into the home.
func allowed(a []string) bool {
	if len(a) == 6 && a[0] == "note" {
		return a[1] == "--request-id" && requestID.MatchString(a[2]) && a[3] == "--json" && a[4] == "--" && a[5] == "-"
	}
	if len(a) == 0 || a[0] != "receipts" {
		return false
	}
	for i := 1; i < len(a); i++ {
		switch a[i] {
		case "--all-pending", "--all-handled", "--all-replies":
		case "--after":
			i++
			if i == len(a) || !digits.MatchString(a[i]) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Running reports whether a pump holds the lock for dir.
func Running(dir string) bool {
	f, err := os.Open(ipc(dir, "pump.lock"))
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

// put publishes b at path so a reader never sees a partial file.
func put(path string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	err = errors.Join(err, f.Chmod(mode), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Ask sends one wrapper call to the pump and waits for the answer. It fails at
// once when no pump is running, so the caller keeps the work and retries.
func Ask(dir string, args []string, stdin string, timeout time.Duration) (Response, error) {
	var res Response
	if !Running(dir) {
		return res, errors.New("the Discord pump is not running")
	}
	b, err := json.Marshal(request{args, stdin})
	if err != nil {
		return res, err
	}
	f, err := os.CreateTemp(ipc(dir, "req"), ".ask-*")
	if err != nil {
		return res, err
	}
	name := strings.TrimPrefix(filepath.Base(f.Name()), ".")
	req, answer := ipc(dir, "req", name), ipc(dir, "res", name)
	_, err = f.Write(b)
	err = errors.Join(err, f.Close())
	if err == nil {
		err = os.Rename(f.Name(), req)
	}
	if err != nil {
		os.Remove(f.Name())
		return res, err
	}
	defer os.Remove(req)
	for deadline := time.Now().Add(timeout); ; time.Sleep(askPoll) {
		b, err := os.ReadFile(answer)
		if err == nil {
			os.Remove(answer)
			return res, json.Unmarshal(b, &res)
		}
		if !os.IsNotExist(err) {
			return res, err
		}
		if time.Now().After(deadline) {
			return res, errors.New("the Discord pump did not answer in time")
		}
	}
}

// answerPending runs every waiting request once.
func answerPending(p Paths, logw io.Writer) error {
	entries, err := os.ReadDir(ipc(p.Dir, "req"))
	if err != nil {
		return err
	}
	box := discordrelay.ExecInbox{Cmd: filepath.Join(p.Root, "bin", "fm-inbox.sh"), Home: p.Home, Stderr: logw}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := ipc(p.Dir, "req", e.Name())
		b, err := os.ReadFile(path)
		if err != nil || os.Remove(path) != nil {
			continue // the caller gave up and took the request back
		}
		var r request
		res := Response{Code: 2}
		if json.Unmarshal(b, &r) == nil && allowed(r.Args) {
			out, code, err := box.Run(r.Stdin, r.Args...)
			if err != nil {
				fmt.Fprintf(logw, "pump: fm-inbox %s: %v\n", r.Args[0], err)
				code = 1
			}
			res = Response{Code: code, Stdout: out}
		} else {
			fmt.Fprintln(logw, "pump: refused a request outside the allowed inbox calls")
		}
		answer, err := json.Marshal(res)
		if err != nil {
			return err
		}
		if err := put(ipc(p.Dir, "res", e.Name()), answer, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func prepare(dir string) error {
	for _, d := range []string{"bin/go-pilot", "config", "pump/req", "pump/res"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return err
		}
	}
	return os.Chmod(dir, 0o700)
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// install makes dst hold b, replacing it atomically and only when it differs.
func install(dst string, b []byte, mode os.FileMode) error {
	if old, err := os.ReadFile(dst); err == nil && bytes.Equal(old, b) {
		return os.Chmod(dst, mode)
	}
	return put(dst, b, mode)
}

// Sync installs or refreshes everything the background loops run from Dir: the
// pump client, the stand-in inbox wrapper, the relay config and the relay.
func Sync(p Paths) error {
	if err := prepare(p.Dir); err != nil {
		return err
	}
	built := func(root, name string) string { return filepath.Join(root, "bin", "go-pilot", name) }
	// Shell only because the voice bridge runs this path with bash.
	standIn := "#!/usr/bin/env bash\nexec " +
		shellQuote(built(p.Dir, "discord-pump")) + " ask " + shellQuote(p.Dir) + " \"$@\"\n"
	copyFile := func(src, dst string, mode os.FileMode) error {
		b, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return install(dst, b, mode)
	}
	return errors.Join(
		copyFile(built(p.Root, "discord-pump"), built(p.Dir, "discord-pump"), 0o700),
		install(filepath.Join(p.Dir, "bin", "fm-inbox.sh"), []byte(standIn), 0o700),
		copyFile(filepath.Join(p.Home, "config", "discord-relay.json"), filepath.Join(p.Dir, "config", "discord-relay.json"), 0o600),
		copyFile(built(p.Root, "discord-relay"), built(p.Dir, "discord-relay"), 0o700),
	)
}

func lock(dir string) (*os.File, error) {
	f, err := os.OpenFile(ipc(dir, "pump.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// Retried because a caller's Running probe holds the lock for an instant.
	for deadline := time.Now().Add(time.Second); ; time.Sleep(10 * time.Millisecond) {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, fmt.Errorf("another pump holds %s: %w", dir, err)
		}
	}
}

// Serve answers requests and keeps Dir current until ctx ends, or returns
// ErrReplaced when exe changes. One pump serves a Dir at a time.
func Serve(ctx context.Context, p Paths, exe string, logw io.Writer) error {
	started, err := os.Stat(exe)
	if err != nil {
		return err
	}
	if err := prepare(p.Dir); err != nil {
		return err
	}
	held, err := lock(p.Dir)
	if err != nil {
		return err
	}
	defer held.Close()
	var synced, fed time.Time
	var lastSyncErr, lastFeedErr string
	// The relay binds its state to its own resolved home, which is Dir.
	inboxHome, err := filepath.EvalSymlinks(p.Dir)
	if err != nil {
		return err
	}
	for {
		if time.Since(synced) >= syncEvery {
			if !synced.IsZero() && discordrelay.Replaced(exe, started) {
				return ErrReplaced
			}
			synced = time.Now()
			msg := ""
			if err := Sync(p); err != nil {
				msg = err.Error()
			}
			if msg != "" && msg != lastSyncErr {
				fmt.Fprintf(logw, "pump: install: %s\n", msg)
			}
			lastSyncErr = msg
			removeStale(p.Dir)
		}
		if err := answerPending(p, logw); err != nil {
			return err
		}
		if time.Since(fed) >= feedEvery {
			fed = time.Now()
			msg := ""
			if err := discordrelay.Feed(p.Home, inboxHome); err != nil {
				msg = err.Error()
			}
			if msg != "" && msg != lastFeedErr {
				fmt.Fprintf(logw, "pump: status events: %s\n", msg)
			}
			lastFeedErr = msg
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(servePoll):
		}
	}
}

// removeStale drops answers whose caller is gone.
func removeStale(dir string) {
	entries, _ := os.ReadDir(ipc(dir, "res"))
	for _, e := range entries {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > staleAge {
			os.Remove(ipc(dir, "res", e.Name()))
		}
	}
}

// Start makes sure a detached pump is serving p and can read the inbox. It
// starts `exe run` in its own session when none holds the lock, so the pump
// outlives the check, terminal pane or shell that started it.
func Start(p Paths, exe string, timeout time.Duration) error {
	if err := prepare(p.Dir); err != nil {
		return err
	}
	if !Running(p.Dir) {
		logf, err := os.OpenFile(LogPath(p.Dir), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		defer logf.Close()
		cmd := exec.Command(exe, "run", "-home", p.Home, "-dir", p.Dir)
		cmd.Stdout, cmd.Stderr, cmd.Dir = logf, logf, p.Dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		// A caller's inherited descriptors, such as held locks, must not
		// follow the pump.
		for fd := 3; fd < 256; fd++ {
			syscall.CloseOnExec(fd)
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		exited := make(chan error, 1)
		go func() { exited <- cmd.Wait() }()
		for deadline := time.Now().Add(timeout); !Running(p.Dir); time.Sleep(askPoll) {
			select {
			case err := <-exited:
				return fmt.Errorf("pump exited at start (%v); see %s", err, LogPath(p.Dir))
			default:
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("pump did not start; see %s", LogPath(p.Dir))
			}
		}
	}
	res, err := Ask(p.Dir, []string{"receipts"}, "", timeout)
	if err == nil && res.Code != 0 {
		err = fmt.Errorf("fm-inbox receipts exited %d", res.Code)
	}
	if err != nil {
		return fmt.Errorf("pump cannot read the inbox: %w; see %s", err, LogPath(p.Dir))
	}
	return nil
}
