package toolinstall

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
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
