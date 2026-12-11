package housekeeping

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// lineReader reads one byte at a time so the file offset always sits just past
// the line returned, which is what a command started inside a shell read loop
// inherits as its standard input.
type lineReader struct{ f *os.File }

// next returns the line and whether a newline ended it; ok is false at end of file.
func (r lineReader) next() (line string, terminated, ok bool) {
	var buf []byte
	b := make([]byte, 1)
	for {
		n, err := r.f.Read(b)
		if n == 1 {
			if b[0] == '\n' {
				return string(buf), true, true
			}
			buf = append(buf, b[0])
		}
		if err != nil {
			return string(buf), false, len(buf) > 0
		}
	}
}

// ifsTab is read -r a b c d e with IFS set to a tab: runs of tabs are one
// separator, leading and trailing tabs are dropped, and the last variable takes
// the rest of the line.
func ifsTab(line string, n int) []string {
	out := make([]string, n)
	s := strings.TrimLeft(line, "\t")
	for i := 0; i < n; i++ {
		if i == n-1 {
			out[i] = strings.TrimRight(s, "\t")
			break
		}
		j := strings.IndexByte(s, '\t')
		if j < 0 {
			out[i] = s
			s = ""
			continue
		}
		out[i] = s[:j]
		s = strings.TrimLeft(s[j:], "\t")
	}
	return out
}

// readFirstWord is read -r VAR: the first line with surrounding blanks removed.
func readFirstWord(line string) string { return strings.Trim(line, " \t\n") }

func (c *Config) errln(format string, a ...any) { fmt.Fprintf(c.Stderr, format+"\n", a...) }

// apply performs the approved candidates of a report. It follows the shell's
// nested read loops exactly, so a refusal part-way leaves earlier items done.
func (c *Config) apply(report, approved, mode string) int {
	if mode != "" && mode != "--execute" {
		c.errln("invalid apply mode")
		return 2
	}
	execute := mode == "--execute"
	receipt := c.State + "/housekeeping-receipts.tsv"
	if !isFile(report) || isLink(report) {
		c.errln("invalid report")
		return 1
	}
	if !isFile(approved) || isLink(approved) {
		c.errln("invalid approval list")
		return 1
	}
	af, err := os.Open(approved)
	if err != nil {
		c.errln("%s: %s", approved, errText(err))
		return 1
	}
	defer af.Close()
	ar := lineReader{af}
	for {
		// while read -r requested || [ -n "$requested" ]: an unterminated last line counts.
		requested, _, ok := ar.next()
		if !ok {
			return 0
		}
		if requested == "" {
			continue
		}
		matched := false
		rf, err := os.Open(report)
		if err != nil {
			c.errln("%s: %s", report, errText(err))
			return 1
		}
		rr := lineReader{rf}
		for {
			// This read has no || [ -n ... ], so an unterminated last line is dropped.
			line, terminated, ok := rr.next()
			if !ok || !terminated {
				break
			}
			f := ifsTab(line, 5)
			class, id, path, action, detail := f[0], f[1], f[2], f[3], f[4]
			if requested != id {
				continue
			}
			matched = true
			skipReceipt, rc := c.applyItem(rf, requested, class, path, action, detail, execute)
			if rc != 0 {
				rf.Close()
				return rc
			}
			if skipReceipt {
				continue
			}
			if execute {
				if err := os.MkdirAll(c.State, 0o777); err != nil {
					c.errln("mkdir: %s", err)
					rf.Close()
					return 1
				}
				rec, err := os.OpenFile(receipt, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o666)
				if err != nil {
					c.errln("%s: %s", receipt, errText(err))
					rf.Close()
					return 1
				}
				fmt.Fprintf(rec, "RECEIPT\t%s\t%s\t%s\n", requested, action, time.Now().UTC().Format("2006-01-02T15:04:05Z"))
				rec.Close()
			}
		}
		rf.Close()
		if !matched {
			c.errln("unapproved item: %s", requested)
			return 1
		}
	}
}

// applyItem handles one matched report row. skipReceipt mirrors the shell's
// continue for a worker dry run.
func (c *Config) applyItem(stdin *os.File, requested, class, path, action, detail string, execute bool) (skipReceipt bool, rc int) {
	switch class + ":" + action {
	case "keep:" + action:
		c.errln("refusing keep item: %s", requested)
		return false, 1
	case "safe:cap":
		c.errln("nothing to remove for within-limit item: %s", requested)
		return false, 1
	case "probably-safe:cache":
		return false, c.applyCache(requested, path, execute)
	case "probably-safe:evidence":
		archive := c.HomeDir + "/data/archive/" + filepath.Base(path)
		if exists(archive) {
			c.errln("refusing archive collision: %s", archive)
			return false, 1
		}
		if execute {
			if err := os.MkdirAll(filepath.Dir(archive), 0o777); err != nil {
				c.errln("mkdir: %v", err)
				return false, 1
			}
			if run(c, nil, "mv", "--", path, archive) != 0 {
				return false, 1
			}
		} else {
			fmt.Fprintf(c.Stdout, "DRY-RUN\t%s\tarchive-to\t%s\n", requested, archive)
		}
	case "safe:log":
		if !isFile(path) || isLink(path) {
			c.errln("refusing non-regular log: %s", path)
			return false, 1
		}
		if !olderThanDays(path, 7, time.Now()) {
			c.errln("refusing recent log: %s", path)
			return false, 1
		}
		if execute {
			if run(c, nil, "rm", "--", path) != 0 {
				return false, 1
			}
		} else {
			fmt.Fprintf(c.Stdout, "DRY-RUN\t%s\t%s\n", requested, path)
		}
	case "probably-safe:worker":
		if !execute {
			fmt.Fprintf(c.Stdout, "DRY-RUN\t%s\tguarded-fm-teardown-required\n", requested)
			return true, 0
		}
		task := strings.TrimPrefix(detail, "task=")
		if i := strings.Index(task, " "); i >= 0 {
			task = task[:i]
		}
		if task == "" {
			c.errln("refusing worker item without task id")
			return false, 1
		}
		if run(c, stdin, c.ScriptDir+"/fm-teardown.sh", task) != 0 {
			return false, 1
		}
	case "probably-safe:process":
		return false, c.applyProcess(requested, path, execute)
	case "probably-safe:branch":
		return false, c.applyBranch(requested, path, detail, execute)
	default:
		c.errln("item is review-only and cannot be applied automatically: %s", requested)
		return false, 1
	}
	return false, 0
}

// run starts a command with the caller's output streams.
func run(c *Config, stdin *os.File, name string, args ...string) int {
	cmd := exec.Command(name, args...)
	cmd.Stdin = stdin
	cmd.Stdout = c.Stdout
	cmd.Stderr = c.Stderr
	if err := cmd.Run(); err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			c.errln("%s: %v", name, err)
			return 127
		}
		return exitCode(err)
	}
	return 0
}

func (c *Config) applyCache(requested, path string, execute bool) int {
	if !isDir(path) || isLink(path) {
		c.errln("refusing non-directory cache: %s", path)
		return 1
	}
	homeReal, err := absDir(c.homeOrHomeDir())
	if err != nil {
		c.errln("cd: %s: %s", c.homeOrHomeDir(), "No such file or directory")
		return 1
	}
	parentReal, err := absDir(filepath.Dir(path))
	if err != nil {
		return 1
	}
	if !strings.HasPrefix(parentReal+"/", homeReal+"/") {
		c.errln("refusing cache outside home: %s", path)
		return 1
	}
	if !lookPath("lsof") {
		c.errln("refusing cache cleanup: lsof unavailable")
		return 1
	}
	out, rc := combined("lsof", "+D", path)
	if trimNL(out) != "" || rc > 1 {
		c.errln("refusing active or unverifiable cache: %s", path)
		return 1
	}
	if execute {
		if run(c, nil, "rm", "-rf", "--", path) != 0 {
			return 1
		}
	} else {
		fmt.Fprintf(c.Stdout, "DRY-RUN\t%s\t%s\n", requested, path)
	}
	return 0
}

func (c *Config) applyProcess(requested, path string, execute bool) int {
	if !strings.HasPrefix(path, "pid:") {
		c.errln("refusing malformed process item: %s", path)
		return 1
	}
	pidStr := strings.TrimPrefix(path, "pid:")
	if !isDigits(pidStr) {
		c.errln("refusing non-numeric process item: %s", path)
		return 1
	}
	if !lookPath("ps") {
		c.errln("refusing process cleanup: ps unavailable")
		return 1
	}
	pid, err := strconv.Atoi(pidStr)
	if err != nil || syscall.Kill(pid, 0) != nil {
		c.errln("refusing missing process: %s", pidStr)
		return 1
	}
	pout, _ := output(nil, "ps", "-o", "ppid=", "-p", pidStr)
	if strings.ReplaceAll(trimNL(pout), " ", "") != "1" {
		c.errln("refusing process with a live parent: %s", pidStr)
		return 1
	}
	cout, _ := output(nil, "ps", "-o", "command=", "-p", pidStr)
	if !profileScratch.MatchString(cout) {
		c.errln("refusing unverified browser process: %s", pidStr)
		return 1
	}
	if !execute {
		fmt.Fprintf(c.Stdout, "DRY-RUN\t%s\tkill\t%s\n", requested, pidStr)
		return 0
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return 1
	}
	for i := 0; i < 6; i++ {
		if syscall.Kill(pid, 0) != nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			return 1
		}
	}
	return 0
}

func (c *Config) applyBranch(requested, path, detail string, execute bool) int {
	if !isDir(path + "/.git") {
		c.errln("refusing changed project: %s", path)
		return 1
	}
	var branch string
	switch {
	case strings.HasSuffix(detail, "-merged-to-main-local-only"):
		branch = strings.TrimSuffix(detail, "-merged-to-main-local-only")
	case strings.HasSuffix(detail, "-merged-github-pr"):
		branch = strings.TrimSuffix(detail, "-merged-github-pr")
	default:
		c.errln("refusing branch without merge evidence: %s", detail)
		return 1
	}
	if strings.HasPrefix(branch, "archive/") || strings.HasPrefix(branch, "refs/archive/") {
		c.errln("refusing archive ref: %s", branch)
		return 1
	}
	wt := worktrees(path)
	if hasLine(wt, "branch refs/heads/"+branch) {
		c.errln("refusing checked-out branch: %s", branch)
		return 1
	}
	for _, w := range worktreePaths(wt) {
		if !isDir(w) {
			continue
		}
		if st, _ := output(nil, "git", "-C", w, "status", "--porcelain"); st != "" {
			c.errln("refusing project with unlanded work: %s", w)
			return 1
		}
	}
	if detail == branch+"-merged-to-main-local-only" {
		if _, rc := output(nil, "git", "-C", path, "merge-base", "--is-ancestor", branch, "main"); rc != 0 {
			c.errln("refusing unmerged branch: %s", branch)
			return 1
		}
	} else {
		// The shell's sed and printf here carry doubled backslashes, so its slug
		// keeps a trailing .git and the head list ends in a literal backslash-n;
		// both are reproduced.
		url, _ := output(nil, "git", "-C", path, "remote", "get-url", "origin")
		slug := doubledBackslashGit.ReplaceAllString(httpsRE.ReplaceAllString(scpRE.ReplaceAllString(trimNL(url), ""), ""), "")
		heads := ghMerged(slug)
		// The shell's printf prints the heads then a literal backslash-n with no newline.
		if !hasLine(heads+"\\n", branch) {
			c.errln("refusing branch without current merged-PR evidence: %s", branch)
			return 1
		}
	}
	if execute {
		if run(c, nil, "git", "-C", path, "branch", "-d", "--", branch) != 0 {
			return 1
		}
	} else {
		fmt.Fprintf(c.Stdout, "DRY-RUN\\t%s\\t%s\\n", requested, branch)
	}
	return 0
}

var (
	profileScratch      = regexp.MustCompile("--user-data-dir=(/tmp|/private/tmp)/")
	doubledBackslashGit = regexp.MustCompile("\\\\.git$")
)
