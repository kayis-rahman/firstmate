package hygiene

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// cleanup runs the routines that sweep --yes acts on and report only plans.
func (e *env) cleanup() {
	fmt.Fprintln(e.out, "-- disk pressure --")
	e.assess()
	fmt.Fprintln(e.out, "-- runner leftovers --")
	e.sweepRunners()
	fmt.Fprintln(e.out, "-- no-mistakes logs and eval --")
	e.sweepRunDirs("run logs", "run-logs", e.settings.LogsDir, e.settings.LogsMaxAge, logAge)
	e.sweepEval()
	fmt.Fprintln(e.out, "-- project branches --")
	e.sweepBranches()
	fmt.Fprintln(e.out, "-- lavish sessions --")
	e.sweepLavish()
	fmt.Fprintln(e.out, "-- agent history --")
	e.sweepHistory()
	fmt.Fprintln(e.out, "-- ios simulators --")
	e.sweepSimulators()
	fmt.Fprintln(e.out, "-- no-mistakes run copies --")
	e.sweepRunCopies()
	// The build-cache steps queue for the heavy-job slot when the disk is under its alarm.
	quiet, release := e.quietWindow()
	fmt.Fprintln(e.out, "-- xcode derived data --")
	if quiet {
		e.sweepDerivedData()
	}
	fmt.Fprintln(e.out, "-- android build leftovers --")
	if quiet {
		e.sweepGradleDaemons()
		e.sweepGradleCaches()
	}
	release()
	fmt.Fprintln(e.out, "-- leaked helper processes --")
	e.sweepLeakedHelpers()
	fmt.Fprintln(e.out, "-- temp build folders --")
	e.sweepTmpBuilds()
	fmt.Fprintln(e.out, "-- mounted images --")
	e.sweepImages()
}

func ageCutoff(days int) time.Time { return time.Now().Add(-time.Duration(days) * 24 * time.Hour) }

// oldTree reports a tree whose newest change is before cutoff. An unreadable
// tree is never old.
func oldTree(p string, cutoff time.Time) bool {
	t := newest(p)
	return !t.IsZero() && t.Before(cutoff)
}

// ---- idle self-hosted runners ----

// runnerCacheDirs are the folders a runner refills on its next job.
var runnerCacheDirs = []string{"_temp", "_tool", "_actions"}

func (e *env) sweepRunners() {
	seen := map[string]bool{}
	for _, root := range e.settings.RunnerRoots {
		work, err := filepath.EvalSymlinks(root)
		if err != nil || seen[work] {
			continue
		}
		seen[work] = true
		for _, name := range runnerCacheDirs {
			p := filepath.Join(work, name)
			if !exists(p) {
				continue
			}
			if e.keep.Blocks(p) {
				fmt.Fprintf(e.out, "skip runner cache %s: kept by keep list\n", p)
				continue
			}
			// Checked again for each folder: a job can start during the sweep.
			busy, err := busyWorkDirs()
			if err != nil {
				fmt.Fprintf(e.out, "skip runner cache %s: %v\n", p, err)
				continue
			}
			running := false
			for _, w := range busy {
				running = running || under(p, w)
			}
			if running {
				fmt.Fprintf(e.out, "skip runner cache %s: its runner has a job running\n", p)
				continue
			}
			e.drop("runner cache", p, filepath.Join(e.settings.ArchiveDir, "videos", "caches", filepath.Base(filepath.Dir(p))+name))
		}
		if filepath.Base(root) == "_work" {
			if diag, err := filepath.EvalSymlinks(filepath.Join(filepath.Dir(root), "_diag")); err == nil {
				e.dropOldFiles("runner logs", diag, ageCutoff(e.settings.RunnerDiagMaxAge))
			}
		}
	}
}

// dropOldFiles removes the regular files under dir that nothing has changed
// since cutoff, and prints one line for the folder.
func (e *env) dropOldFiles(kind, dir string, cutoff time.Time) {
	var files []string
	var size int64
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.ModTime().Before(cutoff) && !e.keep.Blocks(p) {
			files = append(files, p)
			size += diskBytes(p)
		}
		return nil
	})
	if len(files) == 0 {
		return
	}
	if !e.yes {
		fmt.Fprintf(e.out, "would remove %s %s files=%d size=%s\n", kind, dir, len(files), human(size))
		e.freed += size
		return
	}
	var freed int64
	n := 0
	for _, f := range files {
		sz := diskBytes(f)
		if os.Remove(f) == nil {
			freed += sz
			n++
		}
	}
	fmt.Fprintf(e.out, "removed %s %s files=%d size=%s\n", kind, dir, n, human(freed))
	e.freed += freed
}

// ---- no-mistakes logs and eval ----

// logAge is when a run's log folder last mattered: the newest file inside it.
// A folder with no files holds nothing to reclaim (the daemon touches those), so
// it has no age and stays.
func logAge(path, _ string) time.Time {
	var t time.Time
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil && info.ModTime().After(t) {
				t = info.ModTime()
			}
		}
		return nil
	})
	return t
}

// sweepEval removes old eval cases and pools. Anything a process still names is
// in use and stays.
func (e *env) sweepEval() {
	cutoff := ageCutoff(e.settings.EvalMaxAge)
	live := ""
	loaded := false
	for _, sub := range []string{"cases", "pools"} {
		for _, name := range entries(filepath.Join(e.settings.EvalDir, sub)) {
			p := filepath.Join(e.settings.EvalDir, sub, name)
			if !oldTree(p, cutoff) {
				continue
			}
			if e.keep.Blocks(p) {
				fmt.Fprintf(e.out, "skip eval %s: kept by keep list\n", p)
				continue
			}
			if !loaded {
				var err error
				if live, err = liveProcessText(); err != nil {
					fmt.Fprintf(e.out, "skip eval %s: %v\n", e.settings.EvalDir, err)
					return
				}
				loaded = true
			}
			if strings.Contains(live, p) {
				fmt.Fprintf(e.out, "skip eval %s: live run (a process uses it)\n", p)
				continue
			}
			e.drop("eval", p, filepath.Join(e.settings.ArchiveDir, "videos", "eval", sub+"-"+name))
		}
	}
}

// ---- project branches ----

func git(dir string, args ...string) (string, error) {
	return run(2*time.Minute, dir, "git", args...)
}

func lines(s string) (out []string) {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// PRDone reads "gh pr list --json state" output: true when the branch has a PR
// and none of them is still open.
func PRDone(out string) bool {
	var prs []struct{ State string }
	if json.Unmarshal([]byte(out), &prs) != nil || len(prs) == 0 {
		return false
	}
	for _, p := range prs {
		if !strings.EqualFold(p.State, "MERGED") && !strings.EqualFold(p.State, "CLOSED") {
			return false
		}
	}
	return true
}

func prDone(dir, branch string) bool {
	out, err := run(time.Minute, dir, "gh", "pr", "list", "--head", branch, "--state", "all", "--json", "state")
	return err == nil && PRDone(out)
}

// BranchVerdict decides what to do with one local branch: "" to delete it with
// the safe -d, "force" to delete it with -D once its PR is known to be done, or
// a reason to keep it.
func BranchVerdict(name, def string, checkedOut, merged, gone bool) (act, why string) {
	switch {
	case name == def:
		return "keep", "default branch"
	case checkedOut:
		return "keep", "checked out in a worktree"
	case merged:
		return "delete", "merged into " + def
	case gone:
		return "force", "upstream gone"
	}
	return "keep", "not merged and still has an upstream"
}

func defaultBranch(dir string) string {
	if out, err := git(dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		return strings.TrimPrefix(strings.TrimSpace(out), "origin/")
	}
	for _, b := range []string{"main", "master"} {
		if _, err := git(dir, "rev-parse", "--verify", "-q", "refs/heads/"+b); err == nil {
			return b
		}
	}
	return ""
}

func (e *env) sweepBranches() {
	names := entries(e.projects)
	sort.Strings(names)
	for _, name := range names {
		dir := filepath.Join(e.projects, name)
		if !exists(filepath.Join(dir, ".git")) {
			continue
		}
		if e.keep.Blocks(dir) {
			fmt.Fprintf(e.out, "skip branches %s: kept by keep list\n", name)
			continue
		}
		e.pruneRepo(name, dir)
	}
	if !e.pruneRemote {
		fmt.Fprintln(e.out, "skip remote branches: --prune-remote-branches not given")
	}
}

func (e *env) pruneRepo(name, dir string) {
	def := defaultBranch(dir)
	if def == "" {
		fmt.Fprintf(e.out, "skip branches %s: no default branch found\n", name)
		return
	}
	checkedOut := map[string]bool{}
	if out, err := git(dir, "worktree", "list", "--porcelain"); err == nil {
		for _, l := range lines(out) {
			if b, ok := strings.CutPrefix(l, "branch refs/heads/"); ok {
				checkedOut[b] = true
			}
		}
	}
	merged := map[string]bool{}
	for _, ref := range []string{def, "origin/" + def} {
		if out, err := git(dir, "branch", "--merged", ref, "--format=%(refname:short)"); err == nil {
			for _, b := range lines(out) {
				merged[b] = true
			}
		}
	}
	out, err := git(dir, "for-each-ref", "--format=%(refname:short)%09%(upstream:track)", "refs/heads")
	if err != nil {
		fmt.Fprintf(e.out, "skip branches %s: %v\n", name, err)
		return
	}
	for _, l := range lines(out) {
		b, track, _ := strings.Cut(l, "\t")
		act, why := BranchVerdict(b, def, checkedOut[b], merged[b], strings.Contains(track, "gone"))
		if act == "keep" {
			continue
		}
		flag := "-d"
		if act == "force" {
			if !prDone(dir, b) {
				fmt.Fprintf(e.out, "skip branch %s:%s: upstream gone but its PR is not known merged or closed\n", name, b)
				continue
			}
			flag, why = "-D", "upstream gone, PR merged or closed"
		}
		if !e.yes {
			fmt.Fprintf(e.out, "would delete branch %s:%s [%s]\n", name, b, why)
			continue
		}
		if o, err := git(dir, "branch", flag, b); err != nil {
			fmt.Fprintf(e.out, "skip branch %s:%s: %s\n", name, b, strings.TrimSpace(o))
			continue
		}
		fmt.Fprintf(e.out, "deleted branch %s:%s [%s]\n", name, b, why)
	}
	if e.pruneRemote {
		e.pruneRemoteBranches(name, dir, def)
	}
}

// pruneRemoteBranches deletes origin branches whose PR is merged or closed.
func (e *env) pruneRemoteBranches(name, dir, def string) {
	// A dry run reads the remote-tracking refs as they are; only --yes refreshes them.
	if e.yes {
		if _, err := git(dir, "fetch", "--prune", "origin"); err != nil {
			fmt.Fprintf(e.out, "skip remote branches %s: fetch failed\n", name)
			return
		}
	}
	out, err := git(dir, "for-each-ref", "--format=%(refname:short)", "refs/remotes/origin")
	if err != nil {
		return
	}
	for _, ref := range lines(out) {
		b := strings.TrimPrefix(ref, "origin/")
		if b == def || b == "HEAD" || ref == "origin" {
			continue
		}
		if !prDone(dir, b) {
			continue
		}
		if !e.yes {
			fmt.Fprintf(e.out, "would delete remote branch %s:%s [PR merged or closed]\n", name, b)
			continue
		}
		if o, err := git(dir, "push", "origin", "--delete", b); err != nil {
			fmt.Fprintf(e.out, "skip remote branch %s:%s: %s\n", name, b, strings.TrimSpace(o))
			continue
		}
		fmt.Fprintf(e.out, "deleted remote branch %s:%s [PR merged or closed]\n", name, b)
	}
}

// ---- lavish board sessions ----

type lavishSession struct{ file, status, key, base string }

// ParseLavish reads the sessions table "lavish-axi" prints with no arguments:
// rows of file,status,"url",pending_prompts,listener.
func ParseLavish(out string) (res []lavishSession) {
	for _, l := range strings.Split(out, "\n") {
		if !strings.HasPrefix(l, "  /") {
			continue
		}
		f := strings.Split(strings.TrimSpace(l), ",")
		if len(f) < 5 {
			continue
		}
		n := len(f)
		raw := strings.Trim(f[n-3], `"`)
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || !strings.HasPrefix(u.Path, "/session/") {
			continue
		}
		res = append(res, lavishSession{
			file:   strings.Join(f[:n-4], ","),
			status: f[n-4],
			key:    strings.TrimPrefix(u.Path, "/session/"),
			base:   u.Scheme + "://" + u.Host,
		})
	}
	return res
}

// endLavish ends a session by key through the Lavish server, because the CLI's
// own end command needs the file to exist.
// The recorded URL host can be an old LAN address or tailnet name that no longer
// reaches this Mac, so the loopback server on the same port is tried first and
// the recorded host stays as the fallback.
func endLavish(s lavishSession) error {
	var first error
	for _, base := range lavishBases(s) {
		err := postLavishEnd(base, s.key)
		if err == nil {
			return nil
		}
		if first == nil {
			first = err
		}
	}
	return first
}

// lavishBases lists the servers to ask, local first, without repeats.
func lavishBases(s lavishSession) []string {
	bases := []string{s.base}
	if u, err := url.Parse(s.base); err == nil {
		local := u.Scheme + "://127.0.0.1"
		if p := u.Port(); p != "" {
			local += ":" + p
		}
		if local != s.base {
			bases = []string{local, s.base}
		}
	}
	return bases
}

func postLavishEnd(base, key string) error {
	c := http.Client{Timeout: 15 * time.Second}
	resp, err := c.Post(base+"/api/"+key+"/end", "application/json", bytes.NewReader([]byte("{}")))
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("server answered %s", resp.Status)
	}
	return nil
}

func (e *env) sweepLavish() {
	if _, err := exec.LookPath("lavish-axi"); err != nil {
		fmt.Fprintln(e.out, "skip lavish sessions: lavish-axi is not installed")
		return
	}
	out, err := run(time.Minute, "/", "lavish-axi")
	if err != nil {
		fmt.Fprintln(e.out, "skip lavish sessions: lavish-axi could not list them")
		return
	}
	for _, s := range ParseLavish(out) {
		if s.status == "ended" {
			continue
		}
		if _, err := os.Stat(s.file); err == nil || !os.IsNotExist(err) {
			continue
		}
		if err := volumeMounted(s.file); err != nil {
			fmt.Fprintf(e.out, "skip lavish session %s: %v\n", s.file, err)
			continue
		}
		if !e.yes {
			fmt.Fprintf(e.out, "would end lavish session %s [file is gone]\n", s.file)
			continue
		}
		if err := endLavish(s); err != nil {
			fmt.Fprintf(e.out, "skip lavish session %s: %v\n", s.file, err)
			continue
		}
		fmt.Fprintf(e.out, "ended lavish session %s [file is gone]\n", s.file)
	}
}
