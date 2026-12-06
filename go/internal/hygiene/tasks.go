package hygiene

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Tasks answers whether a task id is finished, from the markdown backlog and
// the home's task records.
type Tasks struct {
	Open, Done  map[string]bool
	secondmates map[string]bool
	data, state string
	// Unverifiable, when set, is why no task can be called finished.
	Unverifiable string
}

var (
	itemLine  = regexp.MustCompile(`^- (?:\[([ xX])\] )?(?:\*\*)?([A-Za-z0-9][A-Za-z0-9._-]*)`)
	mateLine  = regexp.MustCompile(`^- ([A-Za-z0-9][A-Za-z0-9._-]*)`)
	tomlStore = regexp.MustCompile(`(?m)^\s*backend\s*=\s*"([^"]*)"`)
)

// LoadTasks reads the backlog, its archive, and the secondmate registry.
func LoadTasks(home, data, state, backendEnv string) Tasks {
	t := Tasks{Open: map[string]bool{}, Done: map[string]bool{}, secondmates: map[string]bool{}, data: data, state: state}
	backend := backendEnv
	if toml, err := os.ReadFile(filepath.Join(home, ".tasks.toml")); backend == "" && err == nil {
		if m := tomlStore.FindSubmatch(toml); m != nil {
			backend = string(m[1])
		}
	}
	if backend != "" && backend != "markdown" {
		t.Unverifiable = "backlog backend is not markdown"
		return t
	}
	backlog, err := os.ReadFile(filepath.Join(data, "backlog.md"))
	if err != nil {
		t.Unverifiable = "backlog unreadable"
		return t
	}
	archive, err := os.ReadFile(filepath.Join(data, "done-archive.md"))
	if err != nil && !os.IsNotExist(err) {
		t.Unverifiable = "backlog archive unreadable"
		return t
	}
	open := false // inside a section whose items are not finished
	for _, line := range strings.Split(string(backlog)+"\n## archive\n"+string(archive), "\n") {
		if h, ok := strings.CutPrefix(line, "## "); ok {
			h = strings.ToLower(strings.TrimSpace(h))
			open = h == "in flight" || h == "queued"
			continue
		}
		m := itemLine.FindStringSubmatch(line)
		switch {
		case m == nil:
		case m[1] == "x" || m[1] == "X":
			t.Done[m[2]] = true
		case m[1] == " " || open:
			t.Open[m[2]] = true
		}
	}
	mates, _ := os.ReadFile(filepath.Join(data, "secondmates.md"))
	for _, line := range strings.Split(string(mates), "\n") {
		if m := mateLine.FindStringSubmatch(line); m != nil {
			t.secondmates[m[1]] = true
		}
	}
	return t
}

// ReferencedByLive returns the live task whose brief or launch brief names the
// task's data folder by path, or "". A finished task's folder that a running
// task still reads from must not be archived.
func (t Tasks) ReferencedByLive(id string) string {
	pat := regexp.MustCompile("data/" + regexp.QuoteMeta(id) + "($|[^A-Za-z0-9_-])")
	metas, _ := filepath.Glob(filepath.Join(t.state, "*.meta"))
	for _, m := range metas {
		live := strings.TrimSuffix(filepath.Base(m), ".meta")
		if live == id {
			continue
		}
		files := []string{filepath.Join(t.data, live, "brief.md"), filepath.Join(t.data, live, "launch-brief.md")}
		extra, _ := filepath.Glob(filepath.Join(t.state, live+".*brief*"))
		for _, f := range append(files, extra...) {
			if data, err := os.ReadFile(f); err == nil && pat.Match(data) {
				return live
			}
		}
	}
	return ""
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// Unfinished returns why the task must be left alone, or "" when it is a task
// that is done (or gone from the backlog) and has no live record.
func (t Tasks) Unfinished(id string) string {
	switch {
	case t.Unverifiable != "":
		return t.Unverifiable
	case t.secondmates[id]:
		return "secondmate record"
	case exists(filepath.Join(t.state, id+".meta")):
		return "task record still live"
	case t.Open[id]:
		return "task not done"
	case t.Done[id]:
		return ""
	}
	for _, f := range []string{"brief.md", "launch-brief.md", "report.md"} {
		if exists(filepath.Join(t.data, id, f)) {
			return ""
		}
	}
	return "not a known task"
}
