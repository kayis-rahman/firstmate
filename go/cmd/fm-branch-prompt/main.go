package main

import (
	"os"
	"path/filepath"

	"github.com/firstmate/firstmate/internal/branchprompt"
)

func main() {
	// The binary lives in bin/go-pilot/, so the tracked root is two levels up.
	exe, err := os.Executable()
	if err != nil {
		os.Stderr.WriteString("fm-branch-prompt: " + err.Error() + "\n")
		os.Exit(1)
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	env := branchprompt.Env{
		ConfigOverride: os.Getenv("FM_CONFIG_OVERRIDE"),
		Home:           os.Getenv("FM_HOME"),
		RootOverride:   os.Getenv("FM_ROOT_OVERRIDE"),
	}
	os.Exit(branchprompt.Run(root, env, os.Stdout, os.Stderr))
}
