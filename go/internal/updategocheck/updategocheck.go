// Package updategocheck inspects pulled shell changes against docs/go-port.md.
// bin/fm-update-go-check.sh owns the contract.
package updategocheck

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Options are the resolved locations one check works against.
type Options struct {
	Root        string // checkout being updated
	PilotConfig string // config/go-pilot of the home
	BuildScript string // fm-go-pilot-build.sh beside the running checkout
}

// portedTool returns the pilot tool name when the inventory in doc records a Go
// port for script.
func portedTool(doc, script string) (string, bool) {
	for _, line := range strings.Split(doc, "\n") {
		cols := strings.Split(line, "|")
		if !strings.HasPrefix(line, "|") || len(cols) < 2 || cols[1] != " "+script+" " {
			continue
		}
		status := ""
		if len(cols) > 5 {
			status = strings.TrimSpace(cols[5])
		}
		if !strings.HasPrefix(status, "ported") && !strings.HasPrefix(status, "direct-go") {
			return "", false
		}
		tool := strings.TrimPrefix(filepath.Base(script), "fm-")
		return strings.TrimSuffix(tool, ".sh"), true
	}
	return "", false
}

// disable removes tool's line from the pilot config and reports whether it did.
func disable(config, tool string) bool {
	data, err := os.ReadFile(config)
	if err != nil {
		return false
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if !slices.Contains(lines, tool) {
		return false
	}
	tmp, err := os.CreateTemp(filepath.Dir(config), filepath.Base(config)+".*")
	if err != nil {
		return false
	}
	defer tmp.Close()
	for _, line := range lines {
		if line != tool {
			if _, err := fmt.Fprintln(tmp, line); err != nil {
				return false
			}
		}
	}
	return os.Rename(tmp.Name(), config) == nil
}

// Run lists the bin/ shell changes in oldCommit..newCommit, switches changed Go
// ports back to shell, and rebuilds the pilot tools. It never blocks an update.
func Run(opts Options, oldCommit, newCommit string, stdout io.Writer) int {
	git := func(args ...string) *exec.Cmd {
		return exec.Command("git", append([]string{"-C", opts.Root}, args...)...)
	}
	for _, commit := range []string{oldCommit, newCommit} {
		if git("rev-parse", "--verify", commit+"^{commit}").Run() != nil {
			fmt.Fprintf(stdout, "go-port-check: skipped (invalid commit range %s..%s)\n", oldCommit, newCommit)
			return 0
		}
	}
	doc, _ := os.ReadFile(opts.Root + "/docs/go-port.md")
	diff, _ := git("diff", "--name-status", oldCommit, newCommit, "--", "bin/*.sh").Output()
	for _, line := range strings.Split(string(diff), "\n") {
		fields := strings.FieldsFunc(line, func(r rune) bool { return r == '\t' })
		if len(fields) == 0 {
			continue
		}
		status, path := fields[0], ""
		if len(fields) > 1 {
			// A rename lists old then new; the destination is the one to inspect.
			path = fields[min(len(fields)-1, 2)]
		}
		fmt.Fprintf(stdout, "changed-shell: %s %s\n", status, path)
		if tool, ok := portedTool(string(doc), path); ok {
			fmt.Fprintf(stdout, "out-of-date-go-port: %s (%s)\n", tool, path)
			if disable(opts.PilotConfig, tool) {
				fmt.Fprintf(stdout, "switched-to-shell: %s\n", tool)
			}
		} else if status == "A" && !strings.HasSuffix(path, "-lib.sh") {
			fmt.Fprintf(stdout, "new-helper-candidate: %s\n", path)
		}
	}

	_, noGo := exec.LookPath("go")
	_, noBuild := exec.LookPath(opts.BuildScript)
	switch {
	case noGo != nil || noBuild != nil:
		fmt.Fprintln(stdout, "go-pilot-build: skipped (go toolchain unavailable)")
	default:
		build := exec.Command(opts.BuildScript)
		build.Env = append(os.Environ(), "FM_ROOT_OVERRIDE="+opts.Root)
		if build.Run() == nil {
			fmt.Fprintln(stdout, "go-pilot-build: ok")
		} else {
			fmt.Fprintln(stdout, "go-pilot-build: failed (non-blocking)")
		}
	}
	return 0
}
