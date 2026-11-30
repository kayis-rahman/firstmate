// Package lavishcapture captures Lavish poll responses durably before any
// summary is presented.
package lavishcapture

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"github.com/firstmate/firstmate/internal/pathx"
)

var ended = regexp.MustCompile(`status: (ended|session_ended)`)

// boardPath resolves the board's directory physically. An unresolvable
// directory leaves only the file name, so the poll itself reports the failure.
func boardPath(arg string, stderr io.Writer) string {
	dir, err := filepath.Abs(pathx.Dirname(arg))
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err == nil {
		var info os.FileInfo
		if info, err = os.Stat(dir); err == nil && !info.IsDir() {
			err = fmt.Errorf("%s: not a directory", dir)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "fm-lavish-capture.sh:", err)
		dir = ""
	}
	return dir + "/" + pathx.Basename(arg)
}

func capture(board, dir string, stderr io.Writer) (string, error) {
	tmp, err := os.CreateTemp(dir, ".capture.*")
	if err != nil {
		return "", err
	}
	defer tmp.Close()
	cmd := exec.Command("lavish-axi", "poll", board)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, tmp, stderr
	if err := cmd.Run(); err != nil {
		os.Remove(tmp.Name())
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", nil // lavish-axi has already said why
		}
		return "", err
	}
	dest := fmt.Sprintf("%s/%s-%d-%d.txt", dir, time.Now().Format("20060102T150405"), os.Getpid(), rand.IntN(32768))
	if err := tmp.Chmod(0o600); err != nil {
		return "", err
	}
	return dest, os.Rename(tmp.Name(), dest)
}

// Run mirrors bin/fm-lavish-capture.sh and returns its exit status.
func Run(args []string, home string, stdout, stderr io.Writer) int {
	loop := len(args) > 0 && args[0] == "--loop"
	if loop {
		args = args[1:]
	}
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: fm-lavish-capture.sh [--loop] <board.html>")
		return 2
	}
	board := boardPath(args[0], stderr)
	dir := home + "/data/lavish-feedback"
	if err := os.MkdirAll(dir, 0o777); err != nil {
		fmt.Fprintln(stderr, "fm-lavish-capture.sh:", err)
		return 1
	}
	for {
		dest, err := capture(board, dir, stderr)
		if err != nil {
			fmt.Fprintln(stderr, "fm-lavish-capture.sh:", err)
		}
		if err != nil || dest == "" {
			return 1
		}
		fmt.Fprintf(stdout, "Captured full Lavish response: %s\n", dest)
		response, _ := os.ReadFile(dest)
		if !loop || ended.Match(response) {
			return 0
		}
	}
}
