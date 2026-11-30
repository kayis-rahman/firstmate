package lavishcapture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunCapturesPrivately(t *testing.T) {
	bin, home := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "lavish-axi"), []byte("#!/bin/sh\necho 'status: ended'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/bin:/usr/bin")
	var out, errOut strings.Builder
	if code := Run([]string{"--loop", filepath.Join(home, "board.html")}, home, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	files, _ := filepath.Glob(home + "/data/lavish-feedback/*")
	if len(files) != 1 {
		t.Fatalf("files: %v", files)
	}
	if info, _ := os.Stat(files[0]); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode())
	}
	if !strings.Contains(out.String(), files[0]) {
		t.Errorf("output %q", out.String())
	}
}

func TestRunFailedPollLeavesNothing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	home := t.TempDir()
	var out, errOut strings.Builder
	if code := Run([]string{"board.html"}, home, &out, &errOut); code != 1 || out.Len() != 0 {
		t.Fatalf("exit %d, output %q", code, out.String())
	}
	if files, _ := os.ReadDir(home + "/data/lavish-feedback"); len(files) != 0 {
		t.Errorf("left %v", files)
	}
}

func TestRunUsage(t *testing.T) {
	var errOut strings.Builder
	if code := Run(nil, "", &errOut, &errOut); code != 2 {
		t.Fatalf("exit %d", code)
	}
}
