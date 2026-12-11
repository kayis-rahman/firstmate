package housekeeping

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	gib = int64(1024 * 1024 * 1024)
)

// scanner holds the state of one scan: the report being written and the roots
// the shell computed once at the top of the script.
type scanner struct {
	c   *Config
	out *os.File
}

// add appends one report row; the id is the cksum of "path:action:detail".
func (s *scanner) add(class, path, action, detail string) {
	fmt.Fprintf(s.out, "%s\t%s\t%s\t%s\t%s\n", class, itemID(path+":"+action+":"+detail), path, action, detail)
}

// sizeBytes is the shell's size_bytes: du -sk times 1024, empty when du says nothing.
func sizeBytes(path string) string {
	out, _ := output(nil, "du", "-sk", path)
	var sb strings.Builder
	for _, l := range lines(out) {
		f := strings.Fields(l)
		if len(f) == 0 {
			sb.WriteString("0\n")
			continue
		}
		n, err := strconv.ParseFloat(f[0], 64)
		if err != nil {
			n = 0
		}
		sb.WriteString(strconv.FormatInt(int64(n*1024), 10) + "\n")
	}
	return trimNL(sb.String())
}

func (s *scanner) scanSize(path string, cap int64) {
	if !exists(path) {
		return
	}
	size := sizeBytes(path)
	n, err := strconv.ParseInt(size, 10, 64)
	if err == nil && n > cap {
		s.add("probably-safe", path, "cap", fmt.Sprintf("%sbytes-over-%dbytes-limit-check-only", size, cap))
	} else {
		// A size that is not a number makes the shell's test fail and take this branch too.
		s.add("safe", path, "cap", fmt.Sprintf("%sbytes-within-%dbytes", size, cap))
	}
}

// crewState is $(fm-crew-state.sh TASK 2>/dev/null || printf 'state: unknown').
func (s *scanner) crewState(task string) string {
	out, rc := output(os.Stdin, s.c.ScriptDir+"/fm-crew-state.sh", task)
	if rc != 0 {
		out += "state: unknown"
	}
	return trimNL(out)
}

func finished(state string) bool {
	return strings.Contains(state, "state: done") || strings.Contains(state, "state: failed")
}

var (
	profileRE = regexp.MustCompile(`^.*[ \t\v\f\r]--user-data-dir=([^ \t\v\f\r]*)`)
	scpRE     = regexp.MustCompile(`^git@github\.com:`)
	httpsRE   = regexp.MustCompile(`^https://github\.com/`)
)

// scanOrphanedBrowsers lists chrome processes whose parent is gone and whose
// profile is a scratch /tmp profile. As in the shell, the pid is the text before
// the first space of the raw ps line, so a line padded with leading spaces
// yields no pid and is skipped.
func (s *scanner) scanOrphanedBrowsers() {
	if !lookPath("ps") {
		return
	}
	out, _ := output(nil, "ps", "ax", "-o", "pid=,command=")
	for _, line := range lines(out) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		exe := f[1]
		if i := strings.LastIndex(exe, "/"); i >= 0 {
			exe = exe[i+1:]
		}
		switch exe {
		case "chrome", "chrome-headless-shell", "Chromium", "chromium":
		default:
			continue
		}
		pid := line
		if i := strings.Index(line, " "); i >= 0 {
			pid = line[:i]
		}
		if pid == "" || strings.Trim(pid, "0123456789") != "" {
			continue
		}
		pout, _ := output(nil, "ps", "-o", "ppid=", "-p", pid)
		if strings.ReplaceAll(trimNL(pout), " ", "") != "1" {
			continue
		}
		m := profileRE.FindStringSubmatch(line)
		profile := ""
		if m != nil {
			profile = m[1]
		}
		if !strings.HasPrefix(profile, "/tmp/") && !strings.HasPrefix(profile, "/private/tmp/") {
			continue
		}
		s.add("probably-safe", "pid:"+pid, "process", fmt.Sprintf("orphaned-browser pid=%s profile=%s", pid, profile))
	}
}

func repoSlug(url string) string {
	url = scpRE.ReplaceAllString(url, "")
	url = httpsRE.ReplaceAllString(url, "")
	return regexp.MustCompile(`\.git$`).ReplaceAllString(url, "")
}

func (s *scanner) mergedHeads(path string) string {
	url, _ := output(nil, "git", "-C", path, "remote", "get-url", "origin")
	slug := repoSlug(trimNL(url))
	if !strings.Contains(slug, "/") {
		return ""
	}
	return ghMerged(slug)
}

// ghMerged is the shell's gh-axi query of merged pull-request head branches.
func ghMerged(slug string) string {
	out, _ := output(nil, "gh-axi", "api", "/repos/"+slug+"/pulls?state=closed&per_page=100", "--paginate", "--jq", ".[] | select(.merged_at != null) | .head.ref")
	return trimNL(out)
}

// worktrees is the output of git worktree list --porcelain.
func worktrees(path string) string {
	out, _ := output(nil, "git", "-C", path, "worktree", "list", "--porcelain")
	return out
}

// worktreePaths is awk '$1 == "worktree" { print $2 }': the second field only.
func worktreePaths(porcelain string) []string {
	var paths []string
	for _, l := range lines(porcelain) {
		f := strings.Fields(l)
		if len(f) >= 2 && f[0] == "worktree" {
			paths = append(paths, f[1])
		}
	}
	return paths
}

func branchCheckedOut(porcelain, branch string) bool {
	for _, l := range lines(porcelain) {
		f := strings.Fields(l)
		if len(f) >= 2 && f[0] == "branch" && f[1] == "refs/heads/"+branch {
			return true
		}
	}
	return false
}

// dirtyWorktree returns the first worktree with uncommitted changes.
func dirtyWorktree(porcelain string) string {
	for _, wt := range worktreePaths(porcelain) {
		if !isDir(wt) {
			continue
		}
		st, _ := output(nil, "git", "-C", wt, "status", "--porcelain")
		if st != "" {
			return wt
		}
	}
	return ""
}

func (s *scanner) scanProject(path string) {
	if _, rc := output(nil, "git", "-C", path, "rev-parse", "--git-dir"); rc != 0 {
		return
	}
	merged := s.mergedHeads(path)
	refs, _ := output(nil, "git", "-C", path, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	for _, branch := range lines(refs) {
		if branch == "" {
			continue
		}
		wt := worktrees(path)
		if hasLine(wt, "branch refs/heads/"+branch) {
			s.add("keep", path, "branch", branch+"-checked-out-in-worktree")
			continue
		}
		if dirty := dirtyWorktree(wt); dirty != "" {
			s.add("keep", path, "branch", branch+"-unlanded-work-in-"+dirty)
			continue
		}
		if strings.HasPrefix(branch, "archive/") || strings.HasPrefix(branch, "refs/archive/") {
			s.add("keep", path, "branch", branch+"-archive-ref")
			continue
		}
		if branchCheckedOut(wt, branch) {
			s.add("keep", path, "branch", branch+"-checked-out-in-worktree")
			continue
		}
		if _, rc := output(nil, "git", "-C", path, "merge-base", "--is-ancestor", branch, "main"); rc == 0 {
			s.add("probably-safe", path, "branch", branch+"-merged-to-main-local-only")
		} else if hasLine(merged+"\n", branch) {
			s.add("probably-safe", path, "branch", branch+"-merged-github-pr")
		} else {
			s.add("keep", path, "branch", branch+"-not-proven-merged")
		}
	}
	arch, _ := output(nil, "git", "-C", path, "for-each-ref", "--format=%(refname:short)", "refs/archive")
	for _, a := range lines(arch) {
		if a != "" {
			s.add("keep", path, "branch", a+"-archive-ref")
		}
	}
}

// scan writes the inventory report to output and prints its path.
func (c *Config) scan(output_ string) int {
	home := c.homeOrHomeDir()
	// The shell runs umask 077 here and keeps it for the rest of the run, so the
	// report, the tools it starts and a later record write are all private.
	syscall.Umask(0o077)
	if err := os.MkdirAll(filepath.Dir(output_), 0o700); err != nil {
		fmt.Fprintf(c.Stderr, "mkdir: %v\n", err)
		return 1
	}
	f, err := os.OpenFile(output_, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		fmt.Fprintf(c.Stderr, "%s: %s\n", output_, errText(err))
		return 1
	}
	defer f.Close()
	if _, err := f.WriteString("class\tid\tpath\taction\tdetail\n"); err != nil {
		return 1
	}
	s := &scanner{c: c, out: f}
	now := time.Now()

	s.scanSize(home+"/.treehouse", 8*gib)
	s.scanSize(home+"/.no-mistakes", 7*gib)
	s.scanSize(home+"/Models/huggingface", 40*gib)
	if !isLink(home + "/.cache/huggingface") {
		s.scanSize(home+"/.cache/huggingface", 40*gib)
	}
	for _, rel := range []string{"/.cache/Homebrew", "/.cache/ms-playwright", "/.cache/go-build", "/Library/Caches/Homebrew", "/Library/Caches/ms-playwright", "/Library/Caches/go-build", "/.cache/uv", "/Library/Caches/uv", "/.cache/huggingface/xet"} {
		path := home + rel
		s.scanSize(path, 2*gib)
		if !exists(path) {
			continue
		}
		switch {
		case isLink(path) || !isDir(path):
			s.add("keep", path, "cache", "not-a-real-directory")
		case !lookPath("lsof"):
			s.add("keep", path, "cache", "lsof-unavailable")
		default:
			out, rc := combined("lsof", "+D", path)
			if trimNL(out) != "" || rc > 1 {
				s.add("keep", path, "cache", "active-or-cannot-verify")
			} else {
				s.add("probably-safe", path, "cache", "inactive-recognized-cache-review-required")
			}
		}
	}
	tmp := os.Getenv("TMPDIR")
	if tmp == "" {
		tmp = "/tmp"
	}
	tmpDirs := append([]string{tmp, home + "/tmp", home + "/.cache/tmp"}, glob(home+"/Library/Caches/*build*")...)
	for _, path := range tmpDirs {
		s.scanSize(path, 1*gib)
	}
	for _, pat := range []string{home + "/.treehouse/*/worktrees/*", home + "/.treehouse/*/*/worktrees/*"} {
		for _, path := range glob(pat) {
			if exists(path) {
				s.add("keep", path, "treehouse-slot", "shared-work-area-requires-live-task-reconciliation")
			}
		}
	}
	for _, pat := range []string{home + "/no-mistakes/logs/*", home + "/.no-mistakes/logs/*"} {
		for _, path := range glob(pat) {
			if !exists(path) {
				continue
			}
			if olderThanDays(path, 7, now) {
				s.add("safe", path, "log", "older-than-7-days")
			} else {
				s.add("keep", path, "log", "within-7-days")
			}
		}
	}
	for _, path := range glob(c.HomeDir + "/data/*") {
		if !isDir(path) {
			continue
		}
		task := filepath.Base(path)
		if !isFile(c.HomeDir + "/state/" + task + ".meta") {
			continue
		}
		if !finished(s.crewState(task)) {
			s.add("keep", path, "evidence", "task-not-proven-finished")
			continue
		}
		if olderThanDays(path, 20, now) {
			s.add("probably-safe", path, "evidence", "older-than-20-days-archive-before-removal")
		} else {
			s.add("keep", path, "evidence", "within-20-days")
		}
	}
	metas := glob(c.HomeDir + "/state/*.meta")
	for _, path := range metas {
		if !isFile(path) {
			continue
		}
		task := strings.TrimSuffix(filepath.Base(path), ".meta")
		workarea := lastWorktree(path)
		if workarea == "" {
			continue
		}
		refs := 0
		for _, m := range metas {
			if hasLineInFile(m, "worktree="+workarea) {
				refs++
			}
		}
		live := s.crewState(task)
		if refs > 1 || !finished(live) {
			s.add("keep", workarea, "worker", fmt.Sprintf("task=%s references=%d %s", task, refs, live))
		} else {
			s.add("probably-safe", workarea, "worker", fmt.Sprintf("task=%s references=%d %s; guarded-fm-teardown-required", task, refs, live))
		}
	}
	for _, path := range glob(c.HomeDir + "/state/*.status") {
		if isFile(path) {
			s.add("keep", path, "worker-record", "status-history-is-not-current-state")
		}
	}
	s.scanOrphanedBrowsers()
	if isDir(c.HomeDir + "/.treehouse") {
		out, _ := output(nil, "df", "-Pk", c.HomeDir+"/.treehouse")
		if ls := lines(out); len(ls) >= 2 {
			if f := strings.Fields(ls[1]); len(f) >= 4 {
				total, e1 := strconv.ParseInt(f[1], 10, 64)
				free, e2 := strconv.ParseInt(f[3], 10, 64)
				if e1 == nil && e2 == nil && total > 0 && isDigits(f[1]) && isDigits(f[3]) {
					fmt.Fprintf(s.out, "capacity\tfilesystem\t%s\tfree-space\t%d%%-free-alert-below-15-refuse-large-work-below-10\n", c.HomeDir+"/.treehouse", free*100/total)
				}
			}
		}
	}
	for _, path := range glob(c.HomeDir + "/projects/*") {
		if isDir(path) {
			s.scanProject(path)
		}
	}
	for _, pat := range []string{c.HomeDir + "/data/*lavish*", c.HomeDir + "/state/*lavish*"} {
		for _, path := range glob(pat) {
			if !exists(path) {
				continue
			}
			if olderThanDays(path, 30, now) {
				s.add("probably-safe", path, "board", "board-older-than-30-days")
			} else {
				s.add("keep", path, "board", "recent-board")
			}
		}
	}
	fmt.Fprintf(c.Stdout, "Scan report: %s\n", output_)
	return 0
}

func isDigits(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }

// lastWorktree is grep '^worktree=' FILE | tail -1 | cut -d= -f2-.
func lastWorktree(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	val := ""
	for _, l := range lines(string(b)) {
		if strings.HasPrefix(l, "worktree=") {
			val = l[len("worktree="):]
		}
	}
	return val
}

// hasLineInFile is grep -Fx for one whole line.
func hasLineInFile(path, want string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return hasLine(string(b), want)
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
