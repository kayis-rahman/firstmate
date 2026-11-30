package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/firstmate/firstmate/internal/modelpreflight"
)

// executable is the shell's [ -x path ].
func executable(path string) bool {
	return path != "" && syscall.Access(path, 1) == nil
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: fm-model-preflight.sh <model>")
		os.Exit(2)
	}
	model := os.Args[1]
	switch model {
	case "", "-", "default":
		return
	}
	tool, pinned := os.LookupEnv("FM_FREE_MODEL_AXI")
	if !pinned {
		tool, _ = exec.LookPath("free-model-axi")
		if local := os.Getenv("HOME") + "/.local/bin/free-model-axi"; tool == "" && executable(local) {
			tool = local
		}
	}
	if !executable(tool) {
		return
	}
	// The shell path needs jq to read the snapshot; both paths tolerate alike.
	if _, err := exec.LookPath("jq"); err != nil {
		fmt.Fprintf(os.Stderr, "model health: jq is not installed; '%s' launches unvalidated (run 'free-model-axi models --json' by hand to health-check it)\n", model)
		return
	}
	snapshot, err := exec.Command(tool, "models", "--json").Output()
	if err != nil {
		snapshot = nil
	}
	os.Exit(modelpreflight.Check(model, snapshot, time.Now().Unix(), os.Getenv("FM_MODEL_PREFLIGHT_MAX_AGE_S"), os.Stderr))
}
