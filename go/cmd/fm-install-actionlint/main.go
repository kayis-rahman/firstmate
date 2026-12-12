package main

import (
	"os"
	"path/filepath"

	"github.com/firstmate/firstmate/internal/toolinstall"
)

func main() {
	// The binary lives in bin/go-pilot/, so bin/ is its directory's parent.
	exe, err := os.Executable()
	if err != nil {
		os.Stderr.WriteString("fm-install-actionlint: " + err.Error() + "\n")
		os.Exit(1)
	}
	os.Exit(toolinstall.Run("actionlint", os.Args[1:], filepath.Dir(filepath.Dir(filepath.Dir(exe))), os.Stderr))
}
