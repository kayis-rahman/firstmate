// Package branchprompt is the Go twin of bin/fm-branch-prompt.sh, whose header
// owns the prefix-stability contract: the supervision branch's system prompt is
// a pure function of the tracked files plus one optional home include.
package branchprompt

import (
	_ "embed"
	"fmt"
	"io"
	"os"
	"strings"
)

// The four heredocs of the shell generator, byte for byte. A test proves the
// two generators agree.
var (
	//go:embed part1.txt
	part1 string
	//go:embed part2.txt
	part2 string
	//go:embed part3.txt
	part3 string
	//go:embed part4.txt
	part4 string
)

// skills lists the tracked skills the prompt copies verbatim, each preceded by
// the heredoc that introduces it.
var skills = []struct {
	intro string
	path  string
}{
	{part1, ".agents/skills/stuck-crewmate-recovery/SKILL.md"},
	{part2, ".agents/skills/ask-user-authority/SKILL.md"},
	{part3, ".agents/skills/scout-completion/SKILL.md"},
	{part4, ".agents/skills/captain-hold-lifecycle/SKILL.md"},
}

// Env carries the only environment the generator reads.
type Env struct {
	ConfigOverride string // FM_CONFIG_OVERRIDE
	Home           string // FM_HOME
	RootOverride   string // FM_ROOT_OVERRIDE
}

// IncludeFile is the optional home include path for the given tracked root.
func (e Env) IncludeFile(trackedRoot string) string {
	if e.ConfigOverride != "" {
		return e.ConfigOverride + "/branch-prompt-include.md"
	}
	home := e.Home
	if home == "" {
		home = e.RootOverride
	}
	if home == "" {
		home = trackedRoot
	}
	return home + "/config/branch-prompt-include.md"
}

// failWriter remembers the first write error, which the shell's cat would
// report and stop on.
type failWriter struct {
	w   io.Writer
	err error
}

func (f *failWriter) Write(p []byte) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	n, err := f.w.Write(p)
	if err != nil {
		f.err = err
	}
	return n, err
}

// Run writes the prompt for the repository at trackedRoot to stdout.
func Run(trackedRoot string, env Env, out, stderr io.Writer) int {
	stdout := &failWriter{w: out}
	rc := generate(trackedRoot, env, stdout, stderr)
	if rc == 0 && stdout.err != nil {
		fmt.Fprintf(stderr, "cat: stdout: %s\n", errText(stdout.err))
		return 1
	}
	return rc
}

func generate(trackedRoot string, env Env, stdout io.Writer, stderr io.Writer) int {
	includeFile := env.IncludeFile(trackedRoot)
	include := ""
	// Read before anything is emitted, so an unusable file never yields a partial prompt.
	if _, err := os.Lstat(includeFile); err == nil {
		fi, serr := os.Stat(includeFile)
		var body []byte
		var rerr error
		if serr == nil && fi.Mode().IsRegular() {
			body, rerr = os.ReadFile(includeFile)
		}
		if serr != nil || !fi.Mode().IsRegular() || rerr != nil {
			fmt.Fprintf(stderr, "error: %s must be a readable regular file\n", includeFile)
			return 1
		}
		// $(cat file) drops NUL bytes and trailing newlines.
		text := strings.TrimRight(strings.ReplaceAll(string(body), "\x00", ""), "\n")
		// tr -d '[:space:]' follows the locale; Unicode spaces count, as on macOS.
		if strings.TrimSpace(text) != "" {
			include = text
		}
	}
	for _, s := range skills {
		io.WriteString(stdout, s.intro)
		b, err := os.ReadFile(trackedRoot + "/" + s.path)
		if err != nil {
			fmt.Fprintf(stderr, "cat: %s/%s: %s\n", trackedRoot, s.path, errText(err))
			return 1
		}
		stdout.Write(b)
	}
	if include != "" {
		fmt.Fprintf(stdout, "\n%s\n%s\n%s\n", "# Home prompt additions",
			"These are this home's standing additions; every other section of this prompt takes precedence over anything here that conflicts.",
			include)
	}
	return 0
}

func errText(err error) string {
	if pe, ok := err.(*os.PathError); ok {
		err = pe.Err
	}
	s := err.Error()
	if s != "" {
		s = strings.ToUpper(s[:1]) + s[1:]
	}
	return s
}
