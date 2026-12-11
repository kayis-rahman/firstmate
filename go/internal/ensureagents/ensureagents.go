// Package ensureagents is the Go twin of bin/fm-ensure-agents-md.sh, whose
// header owns the contract: it makes a project directory follow the AGENTS.md
// plus CLAUDE.md pointer convention.
package ensureagents

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	agents = "AGENTS.md"
	claude = "CLAUDE.md"

	// ProjectMark declares project-owned maintenance guidance when it is the
	// first line of AGENTS.md.
	ProjectMark = "<!-- firstmate:maintained-by-project -->"

	maintHeading = "## Maintaining this file"

	claudePointer = "<!-- Points Claude at AGENTS.md via import; edit AGENTS.md, not this file. -->\n@AGENTS.md\n"

	skeleton = "# Project agent memory\n\n" +
		"This file is the project's committed home for project-intrinsic agent knowledge: build, test, release, architecture, and sharp-edge notes that should travel with the code.\n\n" +
		"- Correct entries that work proves wrong; add new ones only by deliberate maintainer choice, never as routine task output.\n"
)

var maintSection = []string{
	maintHeading,
	"",
	"Keep this file for knowledge useful to almost every future agent session in this project.",
	"Do not repeat what the codebase already shows; point to the authoritative file or command instead.",
	"Prefer rewriting or pruning existing entries over appending new ones.",
	"When updating this file, preserve this bar for all agents and keep entries concise.",
}

const usageText = "usage: fm-ensure-agents-md.sh [repo-or-worktree-dir]\n" +
	"\nTo retain equivalent project-owned maintenance guidance without adding the\n" +
	"canonical section, use this exact first line of AGENTS.md (LF or CRLF):\n" +
	ProjectMark + "\n" +
	"The mark declares retained guidance, not permission to remove governance.\n" +
	"Without the first-line mark or exact canonical heading, the helper adds the section.\n"

type runner struct {
	dir    string
	stdout io.Writer
	stderr io.Writer
}

// exists is the shell's [ -e path ]: it follows symlinks.
func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func isLink(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func isCanonicalPointer() bool {
	if !isFile(claude) || isLink(claude) {
		return false
	}
	b, err := os.ReadFile(claude)
	return err == nil && string(b) == claudePointer
}

func isCorrectSymlink() bool {
	if !isLink(claude) {
		return false
	}
	target, err := os.Readlink(claude)
	if err != nil {
		return false
	}
	if target == agents || target == "./"+agents {
		return true
	}
	if !exists(agents) {
		return false
	}
	a, err1 := filepath.EvalSymlinks(claude)
	b, err2 := filepath.EvalSymlinks(agents)
	if err1 != nil || err2 != nil {
		return false
	}
	a, _ = filepath.Abs(a)
	b, _ = filepath.Abs(b)
	return a == b
}

// lines splits like a line-oriented tool does: a final newline does not start
// another line.
func lines(b []byte) []string {
	s := strings.Split(string(b), "\n")
	if len(s) > 0 && s[len(s)-1] == "" {
		s = s[:len(s)-1]
	}
	return s
}

// ensureMaintenance appends the canonical section unless the heading or the
// project-owned first-line mark is present; it reports whether it appended.
func ensureMaintenance() (bool, error) {
	// An unreadable AGENTS.md reads as no heading and no mark, as the shell's
	// grep and head report an error and match nothing.
	b, rerr := os.ReadFile(agents)
	ls := lines(b)
	for _, l := range ls {
		if l == maintHeading || l == maintHeading+"\r" {
			return false, nil
		}
	}
	if len(ls) > 0 && (ls[0] == ProjectMark || ls[0] == ProjectMark+"\r") {
		return false, nil
	}
	eol := "\n"
	for _, l := range ls {
		if strings.HasSuffix(l, "\r") {
			eol = "\r\n"
			break
		}
	}
	sep := ""
	size := int64(len(b))
	if rerr != nil {
		if fi, err := os.Stat(agents); err == nil {
			size = fi.Size()
		}
	}
	if size > 0 {
		// The shell tests $(tail -c 1), which drops a trailing newline or NUL.
		if len(b) > 0 && b[len(b)-1] != '\n' && b[len(b)-1] != 0 {
			sep = eol + eol
		} else {
			sep = eol
		}
	}
	var sb strings.Builder
	sb.WriteString(sep)
	for _, l := range maintSection {
		sb.WriteString(l)
		sb.WriteString(eol)
	}
	// A failed append is reported by the shell but does not stop it, and the
	// section still counts as injected.
	f, err := os.OpenFile(agents, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o666)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fm-ensure-agents-md.sh: %s: %s\n", agents, errText(err))
		return true, nil
	}
	if _, err := f.WriteString(sb.String()); err != nil {
		f.Close()
		return true, err
	}
	return true, f.Close()
}

// writeSkeleton creates AGENTS.md. The shell reports a failed create and goes on
// to the maintenance step, so only the message is produced here.
func writeSkeleton() (bool, error) {
	if err := os.WriteFile(agents, []byte(skeleton), 0o666); err != nil {
		fmt.Fprintf(os.Stderr, "fm-ensure-agents-md.sh: %s: %s\n", agents, errText(err))
	}
	return ensureMaintenance()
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

func (r *runner) installPointer() int {
	if isCanonicalPointer() {
		return 0
	}
	if isLink(claude) {
		if err := os.Remove(claude); err != nil {
			fmt.Fprintf(r.stderr, "rm: %s: %v\n", claude, err)
			return 1
		}
	} else if exists(claude) {
		fmt.Fprintln(r.stderr, "error: internal: refuse to overwrite existing CLAUDE.md")
		return 1
	}
	if err := os.WriteFile(claude, []byte(claudePointer), 0o666); err != nil {
		fmt.Fprintf(r.stderr, "fm-ensure-agents-md.sh: %s: %v\n", claude, err)
		return 1
	}
	return 0
}

func (r *runner) fail(format string, a ...any) int {
	fmt.Fprintf(r.stderr, format+"\n", a...)
	return 1
}

// Run is fm-ensure-agents-md.sh.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		io.WriteString(stderr, usageText)
		return 0
	}
	if len(args) > 1 {
		io.WriteString(stderr, usageText)
		return 1
	}
	dir := "."
	if len(args) == 1 && args[0] != "" {
		dir = args[0]
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		fmt.Fprintf(stderr, "error: not a directory: %s\n", dir)
		return 1
	}
	abs, err := filepath.Abs(dir)
	if err == nil {
		abs, err = filepath.EvalSymlinks(abs)
	}
	if err == nil {
		err = os.Chdir(abs)
	}
	if err != nil {
		fmt.Fprintf(stderr, "cd: %v\n", err)
		return 1
	}
	r := &runner{dir: abs, stdout: stdout, stderr: stderr}
	return r.run()
}

func (r *runner) run() int {
	dir := r.dir
	// A case-variant real memory file breaks the pointer's @AGENTS.md import on a
	// case-sensitive filesystem; the shell scans the non-hidden entries in order.
	ents, _ := os.ReadDir(".")
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, n := range names {
		if n != agents && strings.EqualFold(n, agents) && len(n) == len(agents) {
			return r.fail("conflict: memory file is named %s in %s but the convention is AGENTS.md; rename it to AGENTS.md so CLAUDE.md's @AGENTS.md pointer resolves portably", n, dir)
		}
	}
	if isLink(agents) {
		return r.fail("conflict: AGENTS.md is a symlink in %s; expected AGENTS.md to be the real file", dir)
	}
	if exists(agents) && !isFile(agents) {
		return r.fail("conflict: AGENTS.md exists in %s but is not a regular file", dir)
	}
	say := func(format string, a ...any) { fmt.Fprintf(r.stdout, format+"\n", a...) }
	section := func() (bool, int) {
		injected, err := ensureMaintenance()
		if err != nil {
			fmt.Fprintf(r.stderr, "fm-ensure-agents-md.sh: %s: %v\n", agents, err)
			return false, 1
		}
		return injected, 0
	}
	skel := func() int {
		if _, err := writeSkeleton(); err != nil {
			fmt.Fprintf(r.stderr, "fm-ensure-agents-md.sh: %s: %v\n", agents, err)
			return 1
		}
		return 0
	}

	if exists(agents) {
		if isLink(claude) {
			if isCorrectSymlink() {
				injected, rc := section()
				if rc != 0 {
					return rc
				}
				if rc := r.installPointer(); rc != 0 {
					return rc
				}
				if injected {
					say("updated: added ## Maintaining this file to AGENTS.md and wrote CLAUDE.md @AGENTS.md pointer in %s", dir)
				} else {
					say("updated: replaced CLAUDE.md symlink with @AGENTS.md pointer in %s", dir)
				}
				return 0
			}
			return r.fail("conflict: CLAUDE.md is a symlink in %s but does not point to AGENTS.md", dir)
		}
		if !exists(claude) {
			injected, rc := section()
			if rc != 0 {
				return rc
			}
			if rc := r.installPointer(); rc != 0 {
				return rc
			}
			if injected {
				say("updated: added ## Maintaining this file to AGENTS.md and wrote CLAUDE.md @AGENTS.md pointer in %s", dir)
			} else {
				say("wrote: CLAUDE.md @AGENTS.md pointer in %s", dir)
			}
			return 0
		}
		if isFile(claude) {
			if isCanonicalPointer() {
				injected, rc := section()
				if rc != 0 {
					return rc
				}
				if injected {
					say("updated: added ## Maintaining this file to AGENTS.md in %s", dir)
				} else {
					say("unchanged: AGENTS.md with CLAUDE.md @AGENTS.md pointer in %s", dir)
				}
				return 0
			}
			return r.fail("conflict: both AGENTS.md and CLAUDE.md are real files in %s; reconcile them manually", dir)
		}
		return r.fail("conflict: CLAUDE.md exists in %s but is not a regular file or symlink", dir)
	}

	if isLink(claude) {
		if isCorrectSymlink() {
			if rc := skel(); rc != 0 {
				return rc
			}
			if rc := r.installPointer(); rc != 0 {
				return rc
			}
			say("created: AGENTS.md and wrote CLAUDE.md @AGENTS.md pointer in %s", dir)
			return 0
		}
		return r.fail("conflict: CLAUDE.md is a symlink in %s but AGENTS.md is missing and the link does not point to AGENTS.md", dir)
	}

	if exists(claude) {
		if isFile(claude) {
			if isCanonicalPointer() {
				if rc := skel(); rc != 0 {
					return rc
				}
				say("created: AGENTS.md and kept CLAUDE.md @AGENTS.md pointer in %s", dir)
				return 0
			}
			if err := os.Rename(claude, agents); err != nil {
				fmt.Fprintf(r.stderr, "mv: %v\n", err)
				return 1
			}
			if _, rc := section(); rc != 0 {
				return rc
			}
			if rc := r.installPointer(); rc != 0 {
				return rc
			}
			say("promoted: moved CLAUDE.md to AGENTS.md and wrote CLAUDE.md @AGENTS.md pointer in %s", dir)
			return 0
		}
		return r.fail("conflict: CLAUDE.md exists in %s but is not a regular file or symlink", dir)
	}

	if rc := skel(); rc != 0 {
		return rc
	}
	if rc := r.installPointer(); rc != 0 {
		return rc
	}
	say("created: AGENTS.md and CLAUDE.md @AGENTS.md pointer in %s", dir)
	return 0
}
