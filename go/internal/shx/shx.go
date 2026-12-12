// Package shx runs external commands the way the ported shell scripts did.
package shx

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// signalGrace is how long a signal handler gets to exit when a child died of a
// signal that may have been sent to the whole process group.
const signalGrace = 500 * time.Millisecond

// Run runs argv on this process's stdio and returns its shell exit status.
func Run(argv ...string) int {
	cmd := command(argv)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return status(cmd.Run(), argv[0], os.Stderr)
}

// Output is $(argv): stdout without NULs and trailing newlines, plus the exit
// status. A nil stderr discards the command's stderr.
func Output(stderr io.Writer, argv ...string) (string, int) {
	var out bytes.Buffer
	cmd := command(argv)
	cmd.Stdout, cmd.Stderr = &out, stderr
	code := status(cmd.Run(), argv[0], stderr)
	return strings.TrimRight(strings.ReplaceAll(out.String(), "\x00", ""), "\n"), code
}

func command(argv []string) *exec.Cmd {
	cmd := exec.Command(argv[0], argv[1:]...)
	if errors.Is(cmd.Err, exec.ErrDot) {
		cmd.Err = nil // the shell runs commands found through relative PATH entries
	}
	cmd.Stdin = os.Stdin
	return cmd
}

func status(err error, name string, stderr io.Writer) int {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			switch ws.Signal() {
			case syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM:
				// Ctrl-C and friends reach this process too. Like bash, let that
				// signal end the run before the child's failure is acted on; a
				// signal sent to the child alone just falls through after this.
				time.Sleep(signalGrace)
			}
			return 128 + int(ws.Signal())
		}
		return exit.ExitCode()
	}
	if stderr != nil {
		fmt.Fprintf(stderr, "%s: %v\n", name, err)
	}
	if errors.Is(err, fs.ErrPermission) {
		return 126
	}
	return 127
}

// TempDir is mktemp -d with an EXIT trap: cleanup removes the directory, and so
// does a fatal signal.
func TempDir(template string) (dir string, cleanup func(), code int) {
	dir, code = Output(os.Stderr, "mktemp", "-d", template)
	if code != 0 {
		return "", func() {}, code
	}
	sigs := make(chan os.Signal, 1)
	for _, s := range []os.Signal{syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM} {
		if !signal.Ignored(s) {
			signal.Notify(sigs, s)
		}
	}
	go func() {
		s := <-sigs
		os.RemoveAll(dir)
		os.Exit(128 + int(s.(syscall.Signal)))
	}()
	return dir, func() { os.RemoveAll(dir) }, 0
}

// Env is ${name:-fallback}.
func Env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
