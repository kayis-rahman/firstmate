package main

import (
	"os"
	"path/filepath"

	"github.com/firstmate/firstmate/internal/gitstrip"
)

// selfPath is the shell entry point installed hooks must keep calling, so a
// hook written by this binary still works when the pilot routes back to shell.
func selfPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "fm-git-strip-ai-trailers.sh"
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Join(filepath.Dir(filepath.Dir(exe)), "fm-git-strip-ai-trailers.sh")
}

func main() {
	os.Exit(gitstrip.Run(os.Args[1:], selfPath(), os.Stderr))
}
