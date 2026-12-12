// Package decisionhold maps the retired decision commands onto
// bin/fm-captain-hold.sh. It is the Go twin of bin/fm-decision-hold.sh, whose
// header owns the contract and is the usage text.
package decisionhold

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"

	"github.com/firstmate/firstmate/internal/shx"
)

// exit unwinds to Run, as exit does in the shell script.
type exit int

type app struct {
	scriptDir, home string
	stdout, stderr  io.Writer
}

func (a *app) captainHold() string { return a.scriptDir + "/fm-captain-hold.sh" }

func (a *app) usage(w io.Writer) {
	data, err := os.ReadFile(a.scriptDir + "/fm-decision-hold.sh")
	if err != nil {
		fmt.Fprintln(a.stderr, err)
		panic(exit(2))
	}
	for i, line := range strings.Split(string(data), "\n") {
		if i == 0 {
			continue
		}
		rest, ok := strings.CutPrefix(line, "#")
		if !ok {
			return
		}
		fmt.Fprintln(w, strings.TrimPrefix(rest, " "))
	}
}

func (a *app) badUsage() {
	a.usage(a.stderr)
	panic(exit(2))
}

func (a *app) fail(format string, args ...any) {
	fmt.Fprintf(a.stderr, "fm-decision-hold: "+format+"\n", args...)
	panic(exit(1))
}

const slugBytes = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-"

func validSlug(v string) bool {
	ascii := true
	for i := 0; i < len(v); i++ {
		if v[i] >= 0x80 {
			ascii = false
		}
	}
	if ascii {
		return v != "" && strings.Trim(v, slugBytes) == ""
	}
	// Which non-ASCII characters fall inside [A-Za-z] depends on bash and the locale.
	_, code := shx.Output(os.Stderr, "bash", "-c", `case "$1" in ''|*[!A-Za-z0-9._-]*) exit 1 ;; esac`, "bash", v)
	return code == 0
}

func (a *app) validateSlug(label, v string) {
	if !validSlug(v) {
		a.fail("%s must be a non-empty privacy-safe slug: %s", label, v)
	}
}

func (a *app) compose(origin, key string) string {
	a.validateSlug("origin-id", origin)
	a.validateSlug("decision-key", key)
	return origin + "-decision-" + key
}

// tasksAxi runs fm-tasks-axi.sh against this home's own data directory.
func (a *app) tasksAxi(stderr io.Writer, args ...string) (string, int) {
	argv := append([]string{"env", "FM_HOME=" + a.home, "FM_DATA_OVERRIDE=", a.scriptDir + "/fm-tasks-axi.sh"}, args...)
	return shx.Output(stderr, argv...)
}

func (a *app) taskShow(id string) (string, bool) {
	out, code := a.tasksAxi(nil, "show", id, "--full")
	return out, code == 0
}

func showField(output, field string) string {
	for _, line := range strings.Split(output, "\n") {
		if v, ok := strings.CutPrefix(line, "  "+field+": "); ok {
			return v
		}
	}
	return ""
}

func blockedBy(show string) string {
	v := strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \t\n\v\f\r", r) {
			return -1
		}
		return r
	}, showField(show, "blocked_by"))
	v = strings.TrimSuffix(strings.TrimPrefix(v, `"`), `"`)
	if v == "-" {
		return ""
	}
	return v
}

func listHasKey(list, key string) bool { return strings.Contains(","+list+",", ","+key+",") }

// recordedField reads "label: value" up to a real or a backslash-n newline.
func recordedField(body, label string) string {
	_, rest, ok := strings.Cut(body, label+": ")
	if !ok {
		return ""
	}
	rest, _, _ = strings.Cut(rest, `\n`)
	rest, _, _ = strings.Cut(rest, "\n")
	return rest
}

// containsInOrder is the shell pattern *first*second*.
func containsInOrder(s, first, second string) bool {
	_, rest, ok := strings.Cut(s, first)
	return ok && strings.Contains(rest, second)
}

// exec replaces this process with fm-captain-hold.sh.
func (a *app) exec(args ...string) {
	path := a.captainHold()
	err := syscall.Exec(path, append([]string{path}, args...), os.Environ())
	fmt.Fprintf(a.stderr, "%s: %v\n", path, err)
	if errors.Is(err, fs.ErrPermission) {
		panic(exit(126))
	}
	panic(exit(127))
}

// decisionFlag takes the value after --decision-file; the shell's second shift
// fails silently when there is none.
func decisionFlag(args []string) (string, []string) {
	if len(args) < 2 {
		panic(exit(1))
	}
	return args[1], args[2:]
}

func (a *app) resolve(args []string) {
	if len(args) < 2 {
		a.badUsage()
	}
	origin, key := args[0], args[1]
	var decisionFile string
	var routed []string
	for rest := args[2:]; len(rest) > 0; {
		switch rest[0] {
		case "--decision-file":
			decisionFile, rest = decisionFlag(rest)
		case "--routed-to":
			dep := ""
			if len(rest) > 1 {
				dep = rest[1]
			}
			a.validateSlug("routed-task", dep)
			routed = append(routed, dep)
			rest = rest[2:]
		default:
			a.badUsage()
		}
	}
	id := a.compose(origin, key)
	if decisionFile == "" {
		a.fail("--decision-file is required")
	}
	if info, err := os.Stat(decisionFile); err != nil || !info.Mode().IsRegular() {
		a.fail("decision file does not exist: %s", decisionFile)
	}
	if len(routed) == 0 {
		a.fail("at least one --routed-to task is required; use answer when the captain's answer routes no work")
	}
	slices.Sort(routed)
	routed = slices.Compact(routed)
	routedCSV := strings.Join(routed, ",")
	raw, err := os.ReadFile(decisionFile)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		fmt.Fprintf(a.stderr, "cat: %s: %v\n", decisionFile, err)
		panic(exit(1))
	}
	text := strings.TrimRight(strings.ReplaceAll(string(raw), "\x00", ""), "\n")
	if text == "" {
		a.fail("decision file must not be empty")
	}
	// The script hashes with one of these tools and refuses without them.
	if _, err := exec.LookPath("shasum"); err != nil {
		if _, err := exec.LookPath("sha256sum"); err != nil {
			a.fail("shasum or sha256sum is required")
		}
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	holdShow, ok := a.taskShow(id)
	if !ok {
		a.fail("captain decision %s does not exist in the active home", id)
	}
	body := showField(holdShow, "body")
	recorded, legacy := false, false
	if containsInOrder(body, "Resolution recorded by fm-decision-hold.", "Routed identities: ") {
		if recordedField(body, "Decision digest") != digest {
			a.fail("captain decision %s records a different captain decision", id)
		}
		if recordedField(body, "Routed identities") != routedCSV {
			a.fail("captain decision %s records different routed work", id)
		}
		recorded, legacy = true, true
	} else if strings.Contains(body, "Resolution recorded by fm-captain-hold.") {
		recorded = true
	}
	for _, dep := range routed {
		show, ok := a.taskShow(dep)
		if !ok {
			a.fail("routed task %s does not exist in the active home", dep)
		}
		if showField(show, "state") == "done" && !recorded {
			a.fail("routed task %s is already done", dep)
		}
		if !listHasKey(blockedBy(show), id) && !recorded {
			a.fail("routed task %s is not durably blocked by %s", dep, id)
		}
	}
	answerFile := decisionFile
	if !legacy {
		tmp, err := os.CreateTemp(shx.Env("TMPDIR", "/tmp"), "fm-decision-hold-resolve.")
		if err != nil {
			fmt.Fprintln(a.stderr, err)
			a.fail("cannot stage the captain decision")
		}
		defer os.Remove(tmp.Name())
		_, err = fmt.Fprintf(tmp, "%s\n\nRouted work:\n- %s\n", raw, strings.Join(routed, "\n- "))
		if closeErr := tmp.Close(); err != nil || closeErr != nil {
			a.fail("cannot stage the captain decision for %s", id)
		}
		answerFile = tmp.Name()
	}
	if shx.Run(a.captainHold(), "answer", id, "--decision-file", answerFile) != 0 {
		panic(exit(1))
	}
	for _, dep := range routed {
		show, ok := a.taskShow(dep)
		if !ok {
			a.fail("routed task %s disappeared before routing", dep)
		}
		if listHasKey(blockedBy(show), id) {
			if _, code := a.tasksAxi(a.stderr, "unblock", dep, "--by", id); code != 0 {
				a.fail("could not route the recorded decision to %s", dep)
			}
		}
	}
	fmt.Fprintf(a.stdout, "resolved: %s -> %s\n", id, strings.Join(routed, " "))
}

func (a *app) run(args []string) {
	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "id":
		if len(args) != 2 {
			a.badUsage()
		}
		fmt.Fprintln(a.stdout, a.compose(args[0], args[1]))
	case "hold":
		if len(args) < 2 {
			a.badUsage()
		}
		id := a.compose(args[0], args[1])
		a.exec(append([]string{"hold", id, "--origin", args[0]}, args[2:]...)...)
	case "complete":
		if len(args) < 2 {
			a.badUsage()
		}
		origin := args[0]
		a.validateSlug("origin-id", origin)
		if len(args) == 2 && args[1] == "--none" {
			a.exec("complete", origin, "--none")
		}
		mapped := []string{"complete", origin}
		for _, key := range args[1:] {
			if key == "--none" {
				a.fail("--none cannot be combined with decision keys")
			}
			mapped = append(mapped, a.compose(origin, key))
		}
		a.exec(mapped...)
	case "resolve":
		a.resolve(args)
	case "answer", "decline", "repair":
		if len(args) < 2 {
			a.badUsage()
		}
		id := a.compose(args[0], args[1])
		var decisionFile string
		for rest := args[2:]; len(rest) > 0; {
			if rest[0] != "--decision-file" {
				a.badUsage()
			}
			decisionFile, rest = decisionFlag(rest)
		}
		a.exec("answer", id, "--decision-file", decisionFile)
	case "verify", "answers", "bind", "unbind", "binding":
		a.exec(append([]string{cmd}, args...)...)
	case "-h", "--help":
		a.usage(a.stdout)
	default:
		a.badUsage()
	}
}

// Run is the command; scriptDir is the bin/ directory holding the shell scripts.
func Run(args []string, scriptDir string, stdout, stderr io.Writer) (code int) {
	root := shx.Env("FM_ROOT_OVERRIDE", scriptDir[:strings.LastIndex(scriptDir, "/")])
	home := shx.Env("FM_HOME", root)
	// The shell script's assignments reach its children when already exported.
	for name, v := range map[string]string{"FM_ROOT": root, "FM_HOME": home} {
		if _, ok := os.LookupEnv(name); ok {
			os.Setenv(name, v)
		}
	}
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(exit)
			if !ok {
				panic(r)
			}
			code = int(e)
		}
	}()
	(&app{scriptDir: scriptDir, home: home, stdout: stdout, stderr: stderr}).run(args)
	return 0
}
