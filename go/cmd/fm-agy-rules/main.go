package main

import (
	"os"
	"path/filepath"

	"github.com/firstmate/firstmate/internal/agyrules"
)

func main() {
	// The binary lives in bin/go-pilot/, so bin/ is its directory's parent.
	exe, err := os.Executable()
	if err != nil {
		os.Stderr.WriteString("fm-agy-rules: " + err.Error() + "\n")
		os.Exit(1)
	}
	os.Exit(agyrules.Run(os.Args[1:], filepath.Dir(filepath.Dir(filepath.Dir(exe))), os.Stderr))
}
