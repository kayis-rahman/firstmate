// fm-pane-park: close the Rex pane of a worker whose agent has exited and bring
// the worker back when its wait clears. bin/fm-pane-park.sh, which runs this
// binary, owns the usage and the contract.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/firstmate/firstmate/internal/panepark"
)

func seconds(name string, fallback int) time.Duration {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil && n >= 0 {
		fallback = n
	}
	return time.Duration(fallback) * time.Second
}

// lockFile takes a non-blocking exclusive lock held until the process exits.
func lockFile(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false, err
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, f.Close()
	}
	heldLocks = append(heldLocks, f) // keep the descriptor open
	return err == nil, err
}

var heldLocks []*os.File

func run(args []string) error {
	state, bin := os.Getenv("FM_STATE_OVERRIDE"), os.Getenv("FM_PANE_PARK_BIN")
	if state == "" || bin == "" {
		return errors.New("run through bin/fm-pane-park.sh")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	lane := &panepark.Lane{
		State:      state,
		Host:       panepark.Shell{Bin: bin, State: state, Self: self},
		Now:        time.Now,
		Grace:      seconds("FM_PANE_PARK_GRACE_SECS", 120),
		ShellGrace: seconds("FM_PANE_PARK_SHELL_GRACE_SECS", 600),
		MateID:     os.Getenv("FM_PANE_PARK_MATE_ID"),
	}
	if s := os.Getenv("REX_SESSION"); s != "" {
		lane.OwnSession = s
	}
	lane.OwnBlock = os.Getenv("REX_BLOCK")

	if len(args) == 0 {
		return errUsage
	}
	verb, args := args[0], args[1:]
	if verb == "sweep" {
		if ok, err := lockFile(filepath.Join(state, ".pane-park-sweep.lock")); err != nil || !ok {
			return err
		}
		lane.Deadline = time.Now().Add(seconds("FM_PANE_PARK_SWEEP_SECS", 45))
		return lane.Sweep()
	}
	if verb == "list" {
		matches, _ := filepath.Glob(filepath.Join(state, "*.pane-park"))
		for _, m := range matches {
			data, err := os.ReadFile(m)
			if err != nil {
				continue
			}
			fmt.Printf("%s\t%s\n", strings.TrimSuffix(filepath.Base(m), ".pane-park"), strings.Join(strings.Fields(string(data)), " "))
		}
		return nil
	}
	if len(args) == 0 || args[0] == "" || strings.ContainsAny(args[0], "/ \n") || strings.HasPrefix(args[0], ".") {
		return errUsage
	}
	id := args[0]
	flags := flag.NewFlagSet(verb, flag.ContinueOnError)
	reason := flags.String("reason", "", "why the worker comes back")
	auto := flags.Bool("auto", false, "skip a relaunch that already failed")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return errUsage
	}
	switch verb {
	case "close":
		return lane.Close(id)
	case "wake", "resume":
		if *reason == "" {
			return errUsage
		}
		if verb == "wake" {
			return lane.Wake(id, *reason, *auto)
		}
		// One relaunch per task; a second caller's reason is already covered,
		// because the fresh worker reads its whole inbox.
		if ok, err := lockFile(filepath.Join(state, ".pane-park-"+id+".lock")); err != nil || !ok {
			return err
		}
		return lane.Resume(id, *reason)
	}
	return errUsage
}

var errUsage = errors.New("usage: fm-pane-park.sh sweep | list | wake|resume <task-id> --reason <text>")

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "fm-pane-park:", err)
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}
