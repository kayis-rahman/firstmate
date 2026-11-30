// fm-calls: one compact line per open captain call across this home's fleet.
//
//	fm-calls [--all]    --all also lists calls the captain parked or deferred
//
// The calls come from bin/fm-bearings-snapshot.sh (every decision), so they are
// the set Bearings reports and the snapshot's own bounds apply. FM_HOME passes
// through. Output is "n|owner|id|question", then "# open=N shown=M
// parked_hidden=K". A failed or unreadable snapshot exits non-zero.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/firstmate/firstmate/internal/calls"
	"github.com/firstmate/firstmate/internal/pathx"
)

func main() {
	args := os.Args[1:]
	all := len(args) == 1 && args[0] == "--all"
	if len(args) != 0 && !all {
		fmt.Fprintln(os.Stderr, "usage: fm-calls [--all]")
		os.Exit(2)
	}
	cmd := exec.Command(pathx.CodeRoot()+"/bin/fm-bearings-snapshot.sh",
		"--json", "--fields", "decisions_open", "--all-decisions")
	cmd.Stderr = os.Stderr
	snapshot, err := cmd.Output()
	if err == nil {
		err = calls.Render(os.Stdout, snapshot, all)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fm-calls:", err)
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			os.Exit(exit.ExitCode())
		}
		os.Exit(1)
	}
}
