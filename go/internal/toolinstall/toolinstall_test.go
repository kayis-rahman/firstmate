package toolinstall

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

var stubs = map[string]string{
	"uname":     `if [ "$1" = -s ]; then echo "$STUB_OS"; else echo "$STUB_ARCH"; fi`,
	"sha256sum": `echo "$STUB_SUM  $1"`,
	"curl": `echo "curl $*" >>"$STUB_LOG"
while [ "$1" != -o ]; do shift; done
: >"$2"`,
	"tar": `echo "tar $*" >>"$STUB_LOG"
: >"$4/herdr-core"`,
	"install": `echo "install $*" >>"$STUB_LOG"
exit 3`,
}

// The pins live in both the shell scripts and here; a change to one side only must fail.
func TestInstallersMatchShellScripts(t *testing.T) {
	bin := t.TempDir()
	for name, body := range stubs {
		if err := os.WriteFile(bin+"/"+name, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FM_HOME", t.TempDir())
	t.Setenv("FM_ROOT_OVERRIDE", "")
	t.Setenv("FM_CONFIG_OVERRIDE", "")
	expected := regexp.MustCompile(`expected ([0-9a-f]{64})`)

	for tool, supported := range map[string]int{"actionlint": 8, "shellcheck": 8, "hc": 5, "herdr": 5} {
		script, err := exec.LookPath("../../../bin/fm-install-" + tool + ".sh")
		if err != nil {
			t.Fatal(err)
		}
		verified := 0
		for _, host := range []string{
			"Linux-x86_64", "Linux-amd64", "Linux-aarch64", "Linux-arm64",
			"Darwin-x86_64", "Darwin-amd64", "Darwin-aarch64", "Darwin-arm64",
			"Linux-riscv64",
		} {
			system, arch, _ := strings.Cut(host, "-")
			t.Setenv("STUB_OS", system)
			t.Setenv("STUB_ARCH", arch)
			dest := t.TempDir() + "/dest"
			compare := func(sum string) string {
				t.Setenv("STUB_SUM", sum)
				run := func(install func(stderr *bytes.Buffer) int) (int, string, string) {
					tmp, log := t.TempDir(), t.TempDir()+"/log"
					t.Setenv("RUNNER_TEMP", tmp)
					t.Setenv("STUB_LOG", log)
					var stderr bytes.Buffer
					code := install(&stderr)
					calls, err := os.ReadFile(log)
					if err != nil && !errors.Is(err, os.ErrNotExist) {
						t.Fatal(err)
					}
					scratch := regexp.MustCompile(regexp.QuoteMeta(tmp) + `/[^/ \n]+`)
					return code, stderr.String(), scratch.ReplaceAllString(string(calls), "TMP")
				}
				code, stderr, calls := run(func(stderr *bytes.Buffer) int {
					cmd := exec.Command(script, dest)
					cmd.Stderr = stderr
					var exit *exec.ExitError
					if err := cmd.Run(); errors.As(err, &exit) {
						return exit.ExitCode()
					} else if err != nil {
						t.Fatal(err)
					}
					return 0
				})
				goCode, goStderr, goCalls := run(func(stderr *bytes.Buffer) int {
					return Run(tool, []string{dest}, "../../..", stderr)
				})
				if goCode != code || goStderr != stderr || goCalls != calls {
					t.Errorf("%s on %s:\nshell exit %d\n%s%s\ngo exit %d\n%s%s",
						tool, host, code, stderr, calls, goCode, goStderr, goCalls)
				}
				return stderr
			}
			if m := expected.FindStringSubmatch(compare(strings.Repeat("0", 64))); m != nil {
				verified++
				compare(m[1])
			}
		}
		if verified != supported {
			t.Errorf("%s: shell installer verified a download on %d platforms, want %d", tool, verified, supported)
		}
	}
}

// A verified download whose binary cannot run here must end both twins with the
// status bash gives the failed launch.
func TestUnrunnableBinaryExitStatus(t *testing.T) {
	bin := t.TempDir()
	for name, body := range map[string]string{
		"uname":     stubs["uname"],
		"sha256sum": stubs["sha256sum"],
		"curl":      stubs["curl"],
		// Writes an ELF header with no program behind it where the archive member goes.
		"tar": `for m in actionlint "shellcheck-v$STUB_VERSION/shellcheck"; do
mkdir -p "$4/$(dirname "$m")"; printf '\177ELF\000\000\000\000' >"$4/$m"; done`,
	} {
		if err := os.WriteFile(bin+"/"+name, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	version, err := exec.Command("../../../bin/fm-lint.sh", "--required-version").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FM_HOME", t.TempDir())
	t.Setenv("FM_ROOT_OVERRIDE", "")
	t.Setenv("FM_CONFIG_OVERRIDE", "")
	t.Setenv("RUNNER_TEMP", t.TempDir())
	t.Setenv("STUB_OS", "Linux")
	t.Setenv("STUB_ARCH", "x86_64")
	t.Setenv("STUB_LOG", os.DevNull)
	t.Setenv("STUB_VERSION", strings.TrimSpace(string(version)))

	for tool, l := range map[string]lintTool{"actionlint": actionlint, "shellcheck": shellcheck} {
		t.Setenv("STUB_SUM", l.archives["Linux-x86_64"].sha256)
		cmd := exec.Command("../../../bin/fm-install-"+tool+".sh", t.TempDir())
		var exit *exec.ExitError
		if err := cmd.Run(); !errors.As(err, &exit) {
			t.Fatalf("%s shell: %v, want a failure", tool, err)
		}
		var stderr bytes.Buffer
		if got := Run(tool, []string{t.TempDir()}, "../../..", &stderr); got != exit.ExitCode() {
			t.Errorf("%s: go exit %d, shell exit %d\n%s", tool, got, exit.ExitCode(), stderr.String())
		}
	}
}

// Ctrl-C reaches the whole process group mid-download: both twins must end with the
// signal's status, not report the killed curl as a failed download.
func TestInterruptedDownloadExitStatus(t *testing.T) {
	bin := t.TempDir()
	for name, body := range map[string]string{
		"uname": stubs["uname"],
		"curl":  `: >"$STUB_READY"; exec sleep 30`,
	} {
		if err := os.WriteFile(bin+"/"+name, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FM_HOME", t.TempDir())
	t.Setenv("FM_CONFIG_OVERRIDE", "")
	t.Setenv("STUB_OS", "Darwin")
	t.Setenv("STUB_ARCH", "arm64")
	if signal.Ignored(syscall.SIGINT) {
		t.Skip("SIGINT is ignored here, so children cannot be interrupted")
	}

	status := func(argv ...string) int {
		ready := t.TempDir() + "/ready"
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = append(os.Environ(), "STUB_READY="+ready, "RUNNER_TEMP="+t.TempDir())
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(ready); err == nil {
				break
			}
			if time.Now().After(deadline) {
				syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				t.Fatalf("%v never reached the download", argv)
			}
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		cmd.Wait()
		ws := cmd.ProcessState.Sys().(syscall.WaitStatus)
		if ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ws.ExitStatus()
	}

	for _, tool := range []string{"actionlint", "shellcheck", "hc", "herdr"} {
		// The binary finds its code root two levels above itself; give it the lint
		// scripts the two lint installers read their version from.
		root := t.TempDir()
		built := root + "/bin/go-pilot/install-" + tool
		if out, err := exec.Command("go", "build", "-o", built, "../../cmd/fm-install-"+tool).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, lint := range []string{"fm-lint.sh", "fm-lint-workflows.sh"} {
			real, err := filepath.Abs("../../../bin/" + lint)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(root+"/bin/"+lint, []byte("#!/bin/sh\nexec '"+real+"' \"$@\"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		script := "../../../bin/fm-install-" + tool + ".sh"
		if got := status(script, t.TempDir()); got != 130 {
			t.Errorf("%s shell: exit %d, want 130", tool, got)
		}
		for i := 0; i < 15; i++ {
			if got := status(built, t.TempDir()); got != 130 {
				t.Errorf("%s go, run %d: exit %d, want 130", tool, i, got)
				break
			}
		}
	}
}
