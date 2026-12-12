// Package toolinstall installs the pinned, verified tool builds. It is the Go
// twin of bin/fm-install-{actionlint,shellcheck,hc,herdr}.sh, whose headers own
// each contract. It runs the same external tools (uname, curl, sha256sum or
// shasum, tar, install, jq) from PATH as the scripts do.
package toolinstall

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"github.com/firstmate/firstmate/internal/shx"
)

// exit unwinds to Run, as exit does in the shell scripts.
type exit int

type installer struct {
	name    string // script name, the message prefix
	root    string // code root holding bin/
	dest    string
	stderr  io.Writer
	cleanup func()
}

type asset struct{ name, sha256 string }

const (
	hcVersion        = "0.1.14"
	herdrVersion     = "0.7.4"
	herdrMinProtocol = 16
	maxBytes         = "25000000"
)

// platform keys are `uname -s`-`uname -m`.
var hcAssets = map[string]asset{
	"Linux-x86_64":  {"linux-x86_64", "e9dbabdead0ce0ce3de51b6f54cc9549efedbb41b2f8448b6932ab0d1442343e"},
	"Linux-aarch64": {"linux-aarch64", "19cef6a2e52f14c22c4b6f3fdaf1a462d2dafc78e8b03fabbfad5b063477a370"},
	"Linux-arm64":   {"linux-aarch64", "19cef6a2e52f14c22c4b6f3fdaf1a462d2dafc78e8b03fabbfad5b063477a370"},
	"Darwin-arm64":  {"macos-aarch64", "ca524329d2e0630219550055dcc71f42aafd85fba356e0d543d6f51244487970"},
	"Darwin-x86_64": {"macos-x86_64", "8e16ec43a17656f80e7d7f98292bf710c60c4aeff52941cca98fb24f37f35028"},
}

var herdrAssets = map[string]asset{
	"Linux-x86_64":  {"herdr-linux-x86_64", "bc0fc02d4ba500f9cac2353a43e67fe036785ecca6eb55378e050fac3c103059"},
	"Linux-aarch64": {"herdr-linux-aarch64", "544e0002de42806d1ab64ccdef3a7e7414f24717b0b6b022bc9e57d2eefd26a2"},
	"Linux-arm64":   {"herdr-linux-aarch64", "544e0002de42806d1ab64ccdef3a7e7414f24717b0b6b022bc9e57d2eefd26a2"},
	"Darwin-arm64":  {"herdr-macos-aarch64", "24992e1625dbdcb18354a59e299e4b263c312400b31396cdc07cd46ed57f24a7"},
	"Darwin-x86_64": {"herdr-macos-x86_64", "ddf430133352e1712413d5d865b34a485546f4658893fc89986257d65a7585a8"},
}

// lintTool is one installer that takes its version from a lint script.
type lintTool struct {
	lintScript, binary, label, repo, versionFlag, tarFlag, member string
	version                                                       func(firstLines string) string
	archives                                                      map[string]asset // name is the archive suffix
}

// both expands the amd64 and arm64 spellings of one OS.
func both(os, amdName, amdSum, armName, armSum string) map[string]asset {
	return map[string]asset{
		os + "-x86_64": {amdName, amdSum}, os + "-amd64": {amdName, amdSum},
		os + "-aarch64": {armName, armSum}, os + "-arm64": {armName, armSum},
	}
}

func merge(a, b map[string]asset) map[string]asset {
	for k, v := range b {
		a[k] = v
	}
	return a
}

var actionlint = lintTool{
	lintScript: "fm-lint-workflows.sh", binary: "actionlint", label: "actionlint",
	repo: "rhysd/actionlint", versionFlag: "-version", tarFlag: "-xzf",
	version: func(out string) string {
		line, _, _ := strings.Cut(out, "\n")
		return strings.TrimPrefix(field(line, 1), "v")
	},
	archives: merge(
		both("Linux", "_linux_amd64.tar.gz", "8aca8db96f1b94770f1b0d72b6dddcb1ebb8123cb3712530b08cc387b349a3d8",
			"_linux_arm64.tar.gz", "325e971b6ba9bfa504672e29be93c24981eeb1c07576d730e9f7c8805afff0c6"),
		both("Darwin", "_darwin_amd64.tar.gz", "5b44c3bc2255115c9b69e30efc0fecdf498fdb63c5d58e17084fd5f16324c644",
			"_darwin_arm64.tar.gz", "aba9ced2dee8d27fecca3dc7feb1a7f9a52caefa1eb46f3271ea66b6e0e6953f")),
}

var shellcheck = lintTool{
	lintScript: "fm-lint.sh", binary: "shellcheck", label: "ShellCheck",
	repo: "koalaman/shellcheck", versionFlag: "--version", tarFlag: "-xJf",
	version: func(out string) string {
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "version:") {
				return field(line, 2)
			}
		}
		return ""
	},
	archives: merge(
		both("Linux", ".linux.x86_64.tar.xz", "8c3be12b05d5c177a04c29e3c78ce89ac86f1595681cab149b65b97c4e227198",
			".linux.aarch64.tar.xz", "12b331c1d2db6b9eb13cfca64306b1b157a86eb69db83023e261eaa7e7c14588"),
		both("Darwin", ".darwin.x86_64.tar.xz", "3c89db4edcab7cf1c27bff178882e0f6f27f7afdf54e859fa041fca10febe4c6",
			".darwin.aarch64.tar.xz", "56affdd8de5527894dca6dc3d7e0a99a873b0f004d7aabc30ae407d3f48b0a79")),
}

// field is awk's $n.
func field(line string, n int) string {
	f := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(f) < n {
		return ""
	}
	return f[n-1]
}

func (in *installer) say(format string, args ...any) {
	fmt.Fprintf(in.stderr, in.name+": "+format+"\n", args...)
}

func (in *installer) die(format string, args ...any) {
	in.say(format, args...)
	panic(exit(1))
}

// must runs a command and exits with its status on failure, as set -e does.
func must(argv ...string) {
	if code := shx.Run(argv...); code != 0 {
		panic(exit(code))
	}
}

func capture(argv ...string) string {
	out, code := shx.Output(os.Stderr, argv...)
	if code != 0 {
		panic(exit(code))
	}
	return out
}

func (in *installer) destination(args []string) {
	if len(args) == 0 || args[0] == "" {
		in.die("1: usage: %s <destination-directory>", in.name)
	}
	in.dest = args[0]
}

func platform() string {
	system := capture("uname", "-s")
	return system + "-" + capture("uname", "-m")
}

func (in *installer) tempDir(label string) string {
	dir, cleanup, code := shx.TempDir(shx.Env("RUNNER_TEMP", shx.Env("TMPDIR", "/tmp")) + "/" + label + ".XXXXXX")
	if code != 0 {
		panic(exit(code))
	}
	in.cleanup = cleanup
	return dir
}

func (in *installer) sha256(path, what string) string {
	var argv []string
	if _, err := exec.LookPath("sha256sum"); err == nil {
		argv = []string{"sha256sum", path}
	} else if _, err := exec.LookPath("shasum"); err == nil {
		argv = []string{"shasum", "-a", "256", path}
	} else {
		in.die("need sha256sum or shasum to verify the %s", what)
	}
	out, _ := shx.Output(os.Stderr, argv...) // a failure shows as a mismatch
	var sums []string
	for _, line := range strings.Split(out, "\n") {
		sums = append(sums, field(line, 1))
	}
	return strings.TrimRight(strings.Join(sums, "\n"), "\n")
}

func (in *installer) place(source, binary string) string {
	target := in.dest + "/" + binary
	must("mkdir", "-p", in.dest)
	must("install", "-m", "0755", source, target)
	return target
}

func (in *installer) lint(t lintTool, args []string) {
	version := capture(in.root+"/bin/"+t.lintScript, "--required-version")
	in.destination(args)
	host := platform()
	a, ok := t.archives[host]
	if !ok {
		in.die("unsupported platform %s; need linux or darwin on amd64/x86_64 or arm64/aarch64", host)
	}
	installed := in.dest + "/" + t.binary
	// 1 is access(2)'s X_OK.
	if syscall.Access(installed, 1) == nil {
		out, _ := shx.Output(nil, installed, t.versionFlag)
		if t.version(out) == version {
			in.say("%s %s already at %s", t.label, version, in.dest)
			must(installed, t.versionFlag)
			return
		}
	}

	archive := t.binary + "_" + version + a.name
	member := t.binary
	if t.binary == "shellcheck" {
		archive = "shellcheck-v" + version + a.name
		member = "shellcheck-v" + version + "/shellcheck"
	}
	url := "https://github.com/" + t.repo + "/releases/download/v" + version + "/" + archive
	tmp := in.tempDir("fm-" + t.binary)
	const attempts = 6
	for n := 1; shx.Run("curl", "-fsSL", url, "-o", tmp+"/"+archive) != 0; n++ {
		if n >= attempts {
			in.die("download failed after %d attempts", attempts)
		}
		in.say("download attempt %d failed; retrying", n)
		must("sleep", strconv.Itoa(1<<(n-1)))
	}
	if got := in.sha256(tmp+"/"+archive, t.label+" archive"); got != a.sha256 {
		in.die("checksum mismatch for %s (expected %s, got %s)", archive, a.sha256, got)
	}
	must("tar", t.tarFlag, tmp+"/"+archive, "-C", tmp)
	// bash launches the new build: its status for one that cannot run here
	// depends on the errno and the bash version.
	must("bash", "-ec", `"$0" "$@"; exit`, in.place(tmp+"/"+member, t.binary), t.versionFlag)
}

// fetch downloads a size-bounded asset and verifies it before anything is installed.
func (in *installer) fetch(tmp, url string, a asset, what string) string {
	path := tmp + "/" + a.name
	in.say("downloading %s from %s", a.name, url)
	if shx.Run("curl", "-fsSL", "--max-filesize", maxBytes, url, "-o", path) != 0 {
		in.die("download failed for %s (bounded at %s bytes)", url, maxBytes)
	}
	if got := in.sha256(path, what); got != a.sha256 {
		in.die("checksum mismatch for %s (expected %s, got %s)", a.name, a.sha256, got)
	}
	return path
}

// reported is the second word of the first --version line.
func reported(binary string) string {
	out, _ := shx.Output(nil, binary, "--version")
	line, _, _ := strings.Cut(out, "\n")
	return field(line, 2)
}

func (in *installer) hc(args []string) {
	in.destination(args)
	host := platform()
	a, ok := hcAssets[host]
	if !ok {
		in.die("unsupported platform %s; official herdr-core assets are linux/macos x86_64 and aarch64", host)
	}
	a.name = "herdr-core-" + a.name + ".tar.gz"
	tmp := in.tempDir("fm-hc-install")
	path := in.fetch(tmp, "https://releases.herdr.dev/core/"+hcVersion+"/"+a.name, a, "herdr-core asset")
	if shx.Run("tar", "-xzf", path, "-C", tmp) != 0 {
		in.die("could not extract %s", a.name)
	}
	if info, err := os.Stat(tmp + "/herdr-core"); err != nil || !info.Mode().IsRegular() {
		in.die("%s did not contain a herdr-core binary", a.name)
	}
	got := reported(in.place(tmp+"/herdr-core", "herdr-core"))
	if got != hcVersion {
		in.die("installed herdr-core reports version '%s', expected %s", got, hcVersion)
	}
	in.say("installed herdr-core %s (protocol generation 1) to %s/herdr-core", got, in.dest)
}

func (in *installer) herdr(args []string) {
	in.destination(args)
	host := platform()
	a, ok := herdrAssets[host]
	if !ok {
		in.die("unsupported platform %s; official Herdr assets are linux/macos x86_64 and aarch64", host)
	}
	tmp := in.tempDir("fm-herdr")
	path := in.fetch(tmp, "https://github.com/herdrdev/herdr/releases/download/v"+herdrVersion+"/"+a.name, a, "Herdr asset")
	installed := in.place(path, "herdr")
	got := reported(installed)
	if got != herdrVersion {
		if got == "" {
			got = "<empty>"
		}
		in.die("installed herdr version is '%s', expected exact pin %s", got, herdrVersion)
	}
	status, code := shx.Output(nil, installed, "status", "--json")
	if code != 0 {
		in.die("could not run 'herdr status --json' after install")
	}
	jq := exec.Command("jq", "-r", ".client.protocol // empty")
	jq.Stdin = strings.NewReader(status)
	out, err := jq.Output()
	if err != nil {
		in.die("jq is required to parse herdr status after install")
	}
	protocol := strings.TrimRight(string(out), "\n")
	if protocol == "" || strings.Trim(protocol, "0123456789") != "" {
		in.die("could not read herdr client protocol from status --json")
	}
	if n, err := strconv.Atoi(protocol); err != nil || n < herdrMinProtocol {
		in.die("herdr protocol %s is below the required floor %d", protocol, herdrMinProtocol)
	}
	in.say("installed herdr %s (protocol %s) to %s", got, protocol, installed)
	must(installed, "--version")
}

// Run installs one tool: actionlint, shellcheck, hc or herdr.
func Run(tool string, args []string, root string, stderr io.Writer) (code int) {
	in := &installer{name: "fm-install-" + tool + ".sh", root: root, stderr: stderr, cleanup: func() {}}
	defer func() {
		in.cleanup()
		if r := recover(); r != nil {
			e, ok := r.(exit)
			if !ok {
				panic(r)
			}
			code = int(e)
		}
	}()
	switch tool {
	case "actionlint":
		in.lint(actionlint, args)
	case "shellcheck":
		in.lint(shellcheck, args)
	case "hc":
		in.hc(args)
	case "herdr":
		in.herdr(args)
	}
	return 0
}
