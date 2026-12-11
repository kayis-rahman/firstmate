package main

import (
	"os"
	"path/filepath"

	"github.com/firstmate/firstmate/internal/devinconfig"
)

func main() {
	// The binary lives in bin/go-pilot/, so bin/ is its directory's parent.
	exe, err := os.Executable()
	if err != nil {
		os.Stderr.WriteString("fm-devin-config: " + err.Error() + "\n")
		os.Exit(1)
	}
	scriptDir := filepath.Dir(filepath.Dir(exe))
	os.Exit(devinconfig.Run(os.Args[1:], scriptDir, os.Getenv("HOME"), os.Getenv("FM_KEEP_AI_TRAILERS"), os.Stdout, os.Stderr))
}
