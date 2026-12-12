package main

import (
	"os"
	"path/filepath"

	"github.com/firstmate/firstmate/internal/decisionhold"
)

func main() {
	// The binary lives in bin/go-pilot/, so bin/ is its directory's parent.
	exe, err := os.Executable()
	if err != nil {
		os.Stderr.WriteString("fm-decision-hold: " + err.Error() + "\n")
		os.Exit(1)
	}
	os.Exit(decisionhold.Run(os.Args[1:], filepath.Dir(filepath.Dir(exe)), os.Stdout, os.Stderr))
}
