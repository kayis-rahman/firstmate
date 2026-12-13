// Command fm-reboot-recovery recovers workers after a host restart.
//
//	fm-reboot-recovery detect                  record boot time; print a line when a restart is pending
//	fm-reboot-recovery list                    list workers whose endpoints died, and which are left alone
//	fm-reboot-recovery relaunch --note TEXT    relaunch them all with one shared note, then clear the pending restart
//
// FM_HOME names the firstmate home (state lives in its state/) and FM_ROOT the
// code root holding bin/ (the bin/fm-reboot-recovery.sh wrapper sets it).
// FM_BOOT_TIME overrides the host boot epoch for tests. A relaunch goes through
// bin/fm-control.sh, so it never discards a worker's local copy; a worker with
// an active no-mistakes run, or one already finished, is listed and left alone.
// detect and list exit 0 so the session-start digest never fails on them.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/firstmate/firstmate/internal/rebootrecovery"
)

func main() {
	home, root := os.Getenv("FM_HOME"), os.Getenv("FM_ROOT")
	if len(os.Args) < 2 || home == "" || root == "" {
		fmt.Fprintln(os.Stderr, "usage: FM_HOME=<home> FM_ROOT=<root> fm-reboot-recovery detect|list|relaunch --note TEXT")
		os.Exit(2)
	}
	state := filepath.Join(home, "state")
	env := rebootrecovery.Env{Home: home, Root: root}
	switch os.Args[1] {
	case "detect":
		boot, err := bootTime()
		if err != nil {
			return
		}
		if pending, err := rebootrecovery.Detect(state, boot); err == nil && pending {
			fmt.Println("the host restarted since the last session; run `fm-reboot-recovery list` for the workers it stopped")
		}
	case "list":
		if !rebootrecovery.Pending(state) {
			return
		}
		for _, c := range env.Candidates() {
			if c.Skip != "" {
				fmt.Printf("skip %s: %s\n", c.ID, c.Reason)
			} else {
				fmt.Printf("relaunch %s\n", c.ID)
			}
		}
	case "relaunch":
		if len(os.Args) != 4 || os.Args[2] != "--note" || os.Args[3] == "" {
			fmt.Fprintln(os.Stderr, "usage: fm-reboot-recovery relaunch --note TEXT")
			os.Exit(2)
		}
		lines, ok := env.Relaunch(os.Args[3])
		for _, l := range lines {
			fmt.Println(l)
		}
		if !ok {
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: fm-reboot-recovery detect|list|relaunch --note TEXT")
		os.Exit(2)
	}
}

func bootTime() (int64, error) {
	if v := os.Getenv("FM_BOOT_TIME"); v != "" {
		return strconv.ParseInt(v, 10, 64)
	}
	return rebootrecovery.BootTime()
}
