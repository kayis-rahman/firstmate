// Command fm-tcc-prompt reports a macOS privacy (TCC) prompt left unanswered.
//
//	fm-tcc-prompt check --state DIR [--min-age SECONDS] [--ps-file FILE]
//
// check prints one line per newly seen prompt older than --min-age (default
// 30) and records it in DIR/.tcc-prompt so each prompt alerts once. It is
// silent off macOS and always exits 0 so a watcher poll never fails on it.
// --ps-file reads `ps -axo pid=,etime=,comm=` output instead of running ps.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/firstmate/firstmate/internal/tccprompt"
)

func usage() {
	fmt.Fprintln(os.Stderr, "usage: fm-tcc-prompt check --state DIR [--min-age SECONDS] [--ps-file FILE]")
	os.Exit(2)
}

func main() {
	args := os.Args[1:]
	if len(args) < 1 || args[0] != "check" {
		usage()
	}
	state, psFile, minAge := "", "", 30
	for i := 1; i < len(args); i += 2 {
		if i+1 >= len(args) {
			usage()
		}
		switch args[i] {
		case "--state":
			state = args[i+1]
		case "--ps-file":
			psFile = args[i+1]
		case "--min-age":
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 0 {
				usage()
			}
			minAge = n
		default:
			usage()
		}
	}
	if state == "" {
		usage()
	}
	var ps string
	switch {
	case psFile != "":
		b, err := os.ReadFile(psFile)
		if err != nil {
			return
		}
		ps = string(b)
	case runtime.GOOS != "darwin":
		return
	default:
		var err error
		if ps, err = tccprompt.ProcessList(); err != nil && ps == "" {
			return
		}
	}
	for _, line := range tccprompt.Check(ps, filepath.Join(state, ".tcc-prompt"), minAge) {
		fmt.Println(line)
	}
}
