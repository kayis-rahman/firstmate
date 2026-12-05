package hygiene

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ---- agent session history ----

var uuidName = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type histSource struct {
	name  string
	age   int
	units []string // files and folders, absolute, under the user's home
}

func children(dir string) (out []string) {
	list, _ := os.ReadDir(dir)
	for _, d := range list {
		out = append(out, filepath.Join(dir, d.Name()))
	}
	return out
}

// historySources lists each tool's session history. Only whole sessions are
// units: Claude's per-project memory folder and every tool's settings, state
// databases, and caches are never listed.
func (e *env) historySources() []histSource {
	h := e.userHome
	var claude, codex, agy []string
	for _, proj := range entries(filepath.Join(h, ".claude", "projects")) {
		for _, c := range children(filepath.Join(h, ".claude", "projects", proj)) {
			name := filepath.Base(c)
			info, err := os.Lstat(c)
			switch {
			case err != nil:
			case info.Mode().IsRegular() && strings.HasSuffix(name, ".jsonl"):
				claude = append(claude, c)
			case info.IsDir() && uuidName.MatchString(name):
				claude = append(claude, c)
			}
		}
	}
	_ = filepath.WalkDir(filepath.Join(h, ".codex", "sessions"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.HasSuffix(d.Name(), ".jsonl") {
			codex = append(codex, p)
		}
		return nil
	})
	for _, base := range []string{filepath.Join(h, ".gemini"), filepath.Join(h, ".agy-acct2", ".gemini")} {
		for _, app := range []string{"antigravity", "antigravity-cli"} {
			for _, sub := range []string{"conversations", "brain"} {
				agy = append(agy, children(filepath.Join(base, app, sub))...)
			}
		}
	}
	return []histSource{
		{"claude", e.settings.HistoryMaxAge, claude},
		{"codex", e.settings.HistoryMaxAge, codex},
		{"antigravity", e.settings.AgyHistoryMaxAge, agy},
	}
}

// planUnits is the tar plan for whole units, with names relative to base.
// Anything that is not a file, folder, or link is left out, so it also stays.
func planUnits(base string, units []string) (plan []packEntry, size int64) {
	for _, u := range units {
		_ = filepath.WalkDir(u, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(base, p)
			if err != nil {
				return nil
			}
			pe := packEntry{rel: filepath.ToSlash(rel), info: info}
			switch mode := info.Mode(); {
			case mode.IsRegular():
				size += diskBytes(p)
			case mode.IsDir():
			case mode&fs.ModeSymlink != 0:
				if pe.link, err = os.Readlink(p); err != nil {
					return nil
				}
			default:
				return nil
			}
			plan = append(plan, pe)
			return nil
		})
	}
	return plan, size
}

func (e *env) sweepHistory() {
	if e.userHome == "" {
		return
	}
	for _, src := range e.historySources() {
		e.archiveHistory(src)
	}
}

// archiveHistory packs a tool's old sessions into one tar on the history share,
// reads it back, and only then removes them locally.
func (e *env) archiveHistory(src histSource) {
	cutoff := ageCutoff(src.age)
	var old []string
	for _, u := range src.units {
		if oldTree(u, cutoff) && !e.keep.Blocks(u) {
			old = append(old, u)
		}
	}
	if len(old) == 0 {
		return
	}
	sort.Strings(old)
	if err := volumeMounted(e.settings.HistoryDir); err != nil {
		fmt.Fprintf(e.out, "skip %s history: %v\n", src.name, err)
		return
	}
	plan, size := planUnits(e.userHome, old)
	dst := filepath.Join(e.settings.HistoryDir, src.name)
	if !e.yes {
		fmt.Fprintf(e.out, "would archive %s history sessions=%d older than %d days size=%s to %s\n", src.name, len(old), src.age, human(size), dst)
		e.freed += size
		return
	}
	if err := archiveReady(e.settings.HistoryDir); err != nil {
		fmt.Fprintf(e.out, "skip %s history: %v\n", src.name, err)
		return
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		fmt.Fprintf(e.out, "skip %s history: %v\n", src.name, err)
		return
	}
	tarPath := freeName(filepath.Join(dst, time.Now().UTC().Format("20060102-150405")), ".tar")
	partial := tarPath + ".partial"
	defer os.Remove(partial)
	if err := writeTar(partial, e.userHome, plan); err != nil {
		fmt.Fprintf(e.out, "skip %s history: archive not written: %v\n", src.name, err)
		return
	}
	if err := verifyTar(partial, plan); err != nil {
		fmt.Fprintf(e.out, "skip %s history: archive did not verify: %v\n", src.name, err)
		return
	}
	if err := os.Rename(partial, tarPath); err != nil {
		fmt.Fprintf(e.out, "skip %s history: %v\n", src.name, err)
		return
	}
	freed, left := removePacked(e.userHome, plan)
	note := ""
	if left > 0 {
		note = fmt.Sprintf(" kept=%d changed", left)
	}
	fmt.Fprintf(e.out, "archived %s history sessions=%d to %s size=%s%s\n", src.name, len(old), tarPath, human(freed), note)
	e.freed += freed
}
