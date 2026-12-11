package hygiene

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	usage       = "Usage: fm-hygiene report [--treehouse-root PATH] | sweep [--yes] [--archive-builds] [--prune-remote-branches] [--old-slot-days N] [--treehouse-root PATH] | alarms | emergency [--yes] (report also takes --old-slot-days N; default 3, 0 turns old-slot cleanup off)"
	gb    int64 = 1 << 30
	// alarms calls a mount "near" while it is within this of its threshold.
	clearMarginGB = 2
)

type env struct {
	out                       io.Writer
	home, state, data, config string
	root                      string // firstmate code root
	userHome, treehouseRoot   string
	cwd                       string
	thresholds                []Threshold
	ladder                    ladder
	settingsErr               error // emergency still runs on a broken config/hygiene
	settings                  Settings
	keep                      KeepList
	tasks                     Tasks
	projects                  string // folder of project clones
	yes, builds, pruneRemote  bool
	freed                     int64
	oldDays                   int                              // an unlanded slot idle this many days is archived, then removed
	cwds                      []string                         // working folders of live processes, read once by lsof
	floorBytes                int64                            // replaces the archive free-space floor when set (tests)
	freeFn                    func(mount string) (int64, bool) // replaces the free-space reader when set (tests)
	level                     level                            // how short of room the internal volume was when the cleanup routines started
}

// Main runs one fm-hygiene command and returns its exit status.
func Main(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	if cmd != "report" && cmd != "sweep" && cmd != "alarms" && cmd != "emergency" {
		fmt.Fprintln(stdout, usage)
		return 2
	}
	or := func(v, d string) string {
		if v != "" {
			return v
		}
		return d
	}
	root := codeRoot(getenv)
	home := or(getenv("FM_HOME"), root)
	if home == "" {
		fmt.Fprintln(stderr, "fm-hygiene: FM_HOME or FM_ROOT_OVERRIDE is required")
		return 2
	}
	e := &env{
		out:      stdout,
		root:     root,
		home:     home,
		state:    or(getenv("FM_STATE_OVERRIDE"), filepath.Join(home, "state")),
		data:     or(getenv("FM_DATA_OVERRIDE"), filepath.Join(home, "data")),
		config:   or(getenv("FM_CONFIG_OVERRIDE"), filepath.Join(home, "config")),
		userHome: getenv("HOME"),
	}
	e.oldDays = defaultOldSlotDays
	e.cwd, _ = os.Getwd()
	e.treehouseRoot = or(getenv("FM_TREEHOUSE_ROOT_OVERRIDE"), or(getenv("TREEHOUSE_ROOT"), e.userHome))
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--treehouse-root" && i+1 < len(args):
			i++
			e.treehouseRoot = args[i]
		case args[i] == "--old-slot-days" && i+1 < len(args):
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				fmt.Fprintln(stderr, usage)
				return 2
			}
			e.oldDays = n
		case (cmd == "sweep" || cmd == "emergency") && (args[i] == "--yes" || args[i] == "-y"):
			e.yes = true
		case cmd == "sweep" && args[i] == "--archive-builds":
			e.builds = true
		case cmd == "sweep" && args[i] == "--prune-remote-branches":
			e.pruneRemote = true
		default:
			fmt.Fprintln(stderr, usage)
			return 2
		}
	}
	var err error
	e.ladder, err = diskLadder(root, e.config)
	if err != nil {
		fmt.Fprintln(stderr, "fm-hygiene:", err)
		return 2
	}
	e.thresholds = ParseThresholds(filepath.Join(e.config, "disk-thresholds"), e.ladder.alarm)
	if cmd == "alarms" {
		e.alarms()
		return 0
	}
	if cmd == "emergency" {
		e.settings, e.settingsErr = LoadSettings(filepath.Join(e.config, "hygiene"), e.userHome, getenv("NM_HOME"))
		if e.settingsErr != nil {
			e.settings = Settings{}
		}
		e.emergency()
		return 0
	}
	if e.userHome == "" {
		err = errors.New("HOME is not set")
	}
	if err == nil {
		e.settings, err = LoadSettings(filepath.Join(e.config, "hygiene"), e.userHome, getenv("NM_HOME"))
	}
	if err == nil {
		e.keep, err = LoadKeepList(filepath.Join(e.config, "hygiene-keep"), e.userHome)
	}
	if err != nil {
		fmt.Fprintln(stderr, "fm-hygiene:", err)
		return 2
	}
	e.tasks = LoadTasks(e.home, e.data, e.state, getenv("TASKS_AXI_BACKEND"))
	e.projects = or(e.settings.ProjectRoot, filepath.Join(e.home, "projects"))
	if cmd == "report" {
		e.report()
	} else {
		e.sweep()
	}
	return 0
}

// codeRoot is the firstmate code root: FM_ROOT_OVERRIDE, else the root above
// <root>/bin/go-pilot/hygiene, which is where bin/fm-go-pilot-build.sh puts this binary.
func codeRoot(getenv func(string) string) string {
	if r := getenv("FM_ROOT_OVERRIDE"); r != "" {
		return r
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	dir := filepath.Dir(exe)
	if filepath.Base(dir) != "go-pilot" || filepath.Base(filepath.Dir(dir)) != "bin" {
		return ""
	}
	return filepath.Dir(filepath.Dir(dir))
}

// ladder is the free-disk limits in whole GB; floor is the spawn floor
// (min-disk-gb in config/lane-capacity), under which a sweep goes deep.
// bin/fm-disk-limits-lib.sh owns them (shared with bin/fm-capacity.sh), so it is asked rather than
// reimplemented here.
type ladder struct{ alarm, emergency, kept, floor int64 }

func diskLadder(root, config string) (l ladder, err error) {
	if root == "" {
		return l, errors.New("cannot find bin/fm-disk-limits-lib.sh: set FM_ROOT_OVERRIDE or run from bin/go-pilot")
	}
	lib := filepath.Join(root, "bin", "fm-disk-limits-lib.sh")
	out, err := exec.Command("bash", "-c", ". \"$1\" && fm_disk_alarm_gb \"$2\" && echo && fm_disk_emergency_gb && echo && printf %s \"$FM_DISK_KEPT_MIN_GB\" && echo && fm_disk_spawn_floor_gb \"$2\"", "bash", lib, config).Output()
	if err != nil {
		return l, fmt.Errorf("cannot derive the disk limits from %s: %v", lib, err)
	}
	var floor float64
	if n, err := fmt.Sscan(string(out), &l.alarm, &l.emergency, &l.kept, &floor); err != nil || n != 4 {
		return l, fmt.Errorf("%s gave no disk limits: %q", lib, strings.TrimSpace(string(out)))
	}
	l.floor = int64(math.Ceil(floor)) // a fractional floor rounds up, like the alarm
	return l, nil
}

// AlarmGB is the ladder's alarm for another command built into bin/go-pilot.
func AlarmGB(getenv func(string) string) (int64, error) {
	root := codeRoot(getenv)
	config := getenv("FM_CONFIG_OVERRIDE")
	if config == "" {
		home := getenv("FM_HOME")
		if home == "" {
			home = root
		}
		config = filepath.Join(home, "config")
	}
	l, err := diskLadder(root, config)
	return l.alarm, err
}

func human(b int64) string {
	switch {
	case b >= gb:
		return fmt.Sprintf("%.1fGB", float64(b)/float64(gb))
	case b >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(b)/(1<<10))
	}
	return fmt.Sprintf("%dB", b)
}

// run executes an external tool and returns its combined output.
func run(timeout time.Duration, dir, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Dir = dir
	c.WaitDelay = time.Second
	out, err := c.CombinedOutput()
	return string(out), err
}

// freeBytes asks df, so a missing or unmounted path reads as unavailable.
func freeBytes(mount string) (int64, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "df", "-Pk", mount).Output()
	if err != nil {
		return 0, false
	}
	lines := strings.Split(string(out), "\n")
	if len(lines) < 2 {
		return 0, false
	}
	f := strings.Fields(lines[1])
	if len(f) < 4 {
		return 0, false
	}
	kb, err := strconv.ParseInt(f[3], 10, 64)
	return kb * 1024, err == nil
}

func (e *env) alarms() {
	for _, t := range e.thresholds {
		free, ok := freeBytes(t.Mount)
		switch {
		case !ok:
		case free < t.GB*gb:
			fmt.Fprintf(e.out, "low\t%s\t%s\n", t.Mount, lowText(t, free))
		case free < (t.GB+clearMarginGB)*gb:
			fmt.Fprintf(e.out, "near\t%s\n", t.Mount)
		}
	}
}

func (e *env) disk() {
	defer e.notifyLowDisk()
	for _, t := range e.thresholds {
		free, ok := freeBytes(t.Mount)
		if !ok {
			fmt.Fprintf(e.out, "disk: %s unavailable\n", t.Mount)
			continue
		}
		fmt.Fprintf(e.out, "disk: %s free=%s threshold=%dGB\n", t.Mount, human(free), t.GB)
		if free < t.GB*gb {
			fmt.Fprintf(e.out, "ALARM: %s free below %dGB\n", t.Mount, t.GB)
		}
	}
}

// entries lists the real sub-folders of dir in name order.
func entries(dir string) (out []string) {
	list, _ := os.ReadDir(dir)
	for _, d := range list {
		if d.IsDir() {
			out = append(out, d.Name())
		}
	}
	return out
}

func (e *env) report() {
	fmt.Fprintln(e.out, "=== fm-hygiene report ===")
	fmt.Fprintln(e.out, "-- disk --")
	e.disk()
	fmt.Fprintln(e.out, "-- treehouse pools --")
	_, bare := e.poolDirs()
	for _, p := range e.pools() {
		scope := "swept"
		if p.foreign {
			scope = "report-only"
		}
		note := ""
		if p.unreadable != "" {
			note = " (" + p.unreadable + ")"
		}
		fmt.Fprintf(e.out, "pool: %s owner=%s scope=%s slots=%d size=%s%s\n", p.label, p.owner, scope, len(p.slots), human(diskBytes(p.dir)), note)
	}
	for _, d := range bare {
		fmt.Fprintf(e.out, "pool: %s owner=unknown scope=report-only slots=0 size=%s (no treehouse state)\n", d, human(diskBytes(d)))
	}
	fmt.Fprintln(e.out, "-- treehouse slots --")
	for _, s := range e.slots() {
		status, class := "available", "idle/unleased (candidate)"
		var why string
		var vids []string
		if s.foreign {
			status, class = "report-only", "owned by "+s.owner+" (NEVER TOUCH)"
		} else {
			why, vids = e.slotVerdict(s)
			switch why {
			case "":
				if len(vids) > 0 {
					class += fmt.Sprintf(" [%d video(s) move to the archive first]", len(vids))
				}
			case "leased", "in-use":
				status, class = why, "held-live ("+why+")"
			default:
				status, class = "kept", why+" (NEVER TOUCH)"
				if oldSlotKind(why) {
					if idle, reason := e.oldSlotCheck(s); reason == "" {
						status, class = "old-unlanded", fmt.Sprintf("%s, idle %s: sweep archives it to %s, then removes it", why, idleText(idle), filepath.Join(e.settings.ArchiveDir, "treehouse-slots"))
					} else {
						class = why + " (NEVER TOUCH: " + reason + ")"
					}
				}
			}
		}
		lease := ""
		if s.lease != "" {
			lease = " lease=" + s.lease
		}
		fmt.Fprintf(e.out, "slot: %s %s status=%s owner=%s%s class=%s\n", s.name, s.path, status, s.owner, lease, class)
	}
	fmt.Fprintln(e.out, "-- evidence --")
	for _, id := range entries(e.data) {
		fmt.Fprintf(e.out, "evidence: %s size=%s\n", id, human(diskBytes(filepath.Join(e.data, id))))
	}
	// The cleanup routines, planned but never acted on: only sweep --yes acts.
	fmt.Fprintln(e.out, "-- cleanup candidates (sweep --yes acts on these) --")
	plan := *e
	plan.yes, plan.pruneRemote, plan.freed = false, false, 0
	fmt.Fprintln(e.out, "-- tool caches --")
	plan.sweepToolCaches()
	plan.cleanup()
	fmt.Fprintln(e.out, "-- emergency reserve --")
	plan.sweepReserve()
	fmt.Fprintf(e.out, "cleanup candidates free (estimated): %s\n", human(plan.freed))
}

func (e *env) sweep() {
	mode := " (dry run)"
	if e.yes {
		mode = " (execute)"
	}
	fmt.Fprintln(e.out, "=== fm-hygiene sweep"+mode+" ===")
	fmt.Fprintln(e.out, "-- treehouse --")
	e.sweepSlots()
	fmt.Fprintln(e.out, "-- scratch --")
	e.sweepScratch()
	fmt.Fprintln(e.out, "-- caches --")
	e.sweepCaches()
	e.sweepToolCaches()
	fmt.Fprintln(e.out, "-- no-mistakes evidence --")
	e.sweepEvidence()
	fmt.Fprintln(e.out, "-- evidence --")
	e.sweepData()
	fmt.Fprintln(e.out, "-- archived build output --")
	e.sweepBuilds()
	e.cleanup()
	// Last, so it is judged against the space the sweep just freed.
	fmt.Fprintln(e.out, "-- emergency reserve --")
	e.sweepReserve()
	fmt.Fprintf(e.out, "space freed (dry-run estimated if dry): %s\n", human(e.freed))
	fmt.Fprintln(e.out, "-- disk --")
	e.disk()
}

// drop plans or performs the removal of one tree and prints the outcome.
func (e *env) drop(kind, path, videoDir string) {
	size := diskBytes(path)
	if !e.yes {
		note := ""
		if v, _ := videos(path); len(v) > 0 {
			note = fmt.Sprintf(" [%d video(s) move to the archive first]", len(v))
		}
		fmt.Fprintf(e.out, "would remove %s %s size=%s%s\n", kind, path, human(size), note)
		e.freed += size
		return
	}
	if err := removeTree(path, e.settings.ArchiveDir, videoDir); err != nil {
		fmt.Fprintf(e.out, "skip %s %s: %v\n", kind, path, err)
		return
	}
	fmt.Fprintf(e.out, "removed %s %s size=%s\n", kind, path, human(size))
	e.freed += size
}

// ---- treehouse ----

// slot is one pool worktree. owner names whose it is and foreign marks a slot
// this home only reports: a secondmate's own pool, or a clone a registered
// secondmate home owns. Foreign slots are never removed.
type slot struct {
	pool, name, path string
	owner, lease     string
	foreign          bool
}

// pool is one treehouse pool folder with its slots.
type pool struct {
	label, dir, owner string
	foreign           bool
	slots             []slot
	unreadable        string
}

// poolBase is the folder that holds the pools.
func (e *env) poolBase() string {
	if exists(filepath.Join(e.treehouseRoot, ".treehouse")) {
		return filepath.Join(e.treehouseRoot, ".treehouse")
	}
	return e.treehouseRoot
}

var mateHome = regexp.MustCompile(`^- ([A-Za-z0-9][A-Za-z0-9._-]*)\b.*\(host: [^;]*; root: [^;]*; home: ([^;)]+);`)
var mateHomeLocal = regexp.MustCompile(`^- ([A-Za-z0-9][A-Za-z0-9._-]*)\b.*\(home: ([^;)]+);`)

// mateHomes maps each registered secondmate's home folder to its name.
func (e *env) mateHomes() map[string]string {
	out := map[string]string{}
	data, _ := os.ReadFile(filepath.Join(e.data, "secondmates.md"))
	for _, line := range strings.Split(string(data), "\n") {
		m := mateHome.FindStringSubmatch(line)
		if m == nil {
			m = mateHomeLocal.FindStringSubmatch(line)
		}
		if m != nil && !under(e.home, strings.TrimSpace(m[2])) {
			out[strings.TrimSpace(m[2])] = m[1]
		}
	}
	return out
}

// repoOwner names the secondmate whose home holds the clone behind a slot, or "".
func (e *env) repoOwner(path string, mates map[string]string) string {
	if len(mates) == 0 {
		return ""
	}
	dir, err := run(time.Minute, path, "git", "rev-parse", "--git-common-dir")
	if err != nil {
		return ""
	}
	dir = strings.TrimSpace(dir)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(path, dir)
	}
	for home, name := range mates {
		for _, s := range spellings(dir) {
			if under(s, home) {
				return name
			}
		}
	}
	return ""
}

// poolDirs finds every pool under the treehouse root: a folder with a
// treehouse-state.json, including the ones a secondmate keeps in its own root
// (<root>/<id>/.treehouse/<pool>). Pools are not descended into.
func (e *env) poolDirs() (dirs []string, empty []string) {
	base := e.poolBase()
	var walk func(dir string, depth int) bool
	walk = func(dir string, depth int) bool {
		if exists(filepath.Join(dir, "treehouse-state.json")) {
			dirs = append(dirs, dir)
			return true
		}
		if depth >= 4 {
			return false
		}
		found := false
		for _, sub := range entries(dir) {
			if walk(filepath.Join(dir, sub), depth+1) {
				found = true
			}
		}
		return found
	}
	for _, top := range entries(base) {
		if !walk(filepath.Join(base, top), 1) {
			empty = append(empty, filepath.Join(base, top))
		}
	}
	sort.Strings(dirs)
	return dirs, empty
}

// pools reads every pool under the treehouse root.
func (e *env) pools() (out []pool) {
	base := e.poolBase()
	mates := e.mateHomes()
	dirs, _ := e.poolDirs()
	for _, dir := range dirs {
		label, _ := filepath.Rel(base, dir)
		p := pool{label: label, dir: dir, owner: "this home"}
		nested := strings.Contains(label, string(filepath.Separator))
		if nested {
			parts := strings.Split(label, string(filepath.Separator))
			p.foreign, p.owner = true, "nested root "+parts[0]
			if parts[0] == "fm-secondmate" && len(parts) > 1 {
				id := parts[1]
				if len(id) > 8 {
					id = id[:8]
				}
				p.owner = "secondmate root " + id
			}
		}
		data, err := os.ReadFile(filepath.Join(dir, "treehouse-state.json"))
		var st struct {
			Worktrees []struct {
				Name        string
				Path        string
				Leased      bool
				LeaseHolder string `json:"lease_holder"`
			}
		}
		if err != nil || json.Unmarshal(data, &st) != nil {
			p.unreadable = "unreadable state"
			out = append(out, p)
			continue
		}
		for _, w := range st.Worktrees {
			if !filepath.IsAbs(w.Path) || !exists(w.Path) {
				continue
			}
			s := slot{pool: label, name: w.Name, path: w.Path, owner: p.owner, foreign: p.foreign}
			if w.Leased {
				s.lease = w.LeaseHolder
			}
			if !s.foreign {
				if mate := e.repoOwner(w.Path, mates); mate != "" {
					s.foreign, s.owner = true, "secondmate "+mate
				}
			}
			p.slots = append(p.slots, s)
		}
		sort.Slice(p.slots, func(i, j int) bool { return p.slots[i].path < p.slots[j].path })
		if len(p.slots) > 0 && !p.foreign {
			allForeign := true
			for _, s := range p.slots {
				allForeign = allForeign && s.foreign
			}
			if allForeign {
				p.foreign, p.owner = true, p.slots[0].owner
			}
		}
		out = append(out, p)
	}
	return out
}

// slots lists every slot of every pool.
func (e *env) slots() (out []slot) {
	for _, p := range e.pools() {
		out = append(out, p.slots...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out
}

func (e *env) heldByTask(path string) bool {
	metas, _ := filepath.Glob(filepath.Join(e.state, "*.meta"))
	for _, m := range metas {
		data, err := os.ReadFile(m)
		if err != nil {
			return true // cannot tell, so treat as held
		}
		for _, line := range strings.Split(string(data), "\n") {
			for _, key := range []string{"worktree=", "home="} {
				if v, ok := strings.CutPrefix(line, key); ok && v != "" {
					for _, s := range spellings(path) {
						for _, held := range spellings(v) {
							if under(held, s) {
								return true
							}
						}
					}
				}
			}
		}
	}
	return false
}

var previewTag = regexp.MustCompile(`(?m)^\s+\S+\s+\[([^\]\n]+)\]\s`)

// ClassifyPreview reads a single-target "treehouse destroy" dry run: "" means
// treehouse itself calls the slot disposable, anything else is why it stays.
func ClassifyPreview(out string) string {
	m := previewTag.FindAllStringSubmatch(out, -1)
	if len(m) != 1 {
		return "unverified"
	}
	if m[0][1] == "disposable" && strings.Contains(out, "would destroy 1 worktree") {
		return ""
	}
	if m[0][1] == "disposable" {
		return "unverified"
	}
	return m[0][1]
}

// slotVerdict returns why a slot must stay, or "" when it can go, and the
// untracked videos that must move to the archive before it goes. The git stash
// is repository-wide, so it says nothing about one slot and is not consulted.
func (e *env) slotVerdict(s slot) (string, []string) {
	switch {
	case e.keep.Blocks(s.path):
		return "kept by keep list", nil
	case e.heldByTask(s.path):
		return "held by live task", nil
	case (e.cwd != "" && under(e.cwd, s.path)) || (e.root != "" && under(e.root, s.path)):
		return "running from it", nil
	}
	// Dry run: treehouse decides; nothing is removed without --yes.
	out, err := run(2*time.Minute, "/", "treehouse", "destroy", s.path)
	if err != nil {
		return "unverified", nil
	}
	if why := ClassifyPreview(out); why != "" {
		return why, nil
	}
	// treehouse ignores ignored files; a video among them moves to the archive
	// first, so the slot is no longer stuck for it and no video is lost.
	untracked, err := untrackedVideos(s.path)
	if err != nil {
		return "unreadable", nil
	}
	return "", untracked
}

// untrackedVideos lists the videos in a slot that git does not track.
func untrackedVideos(path string) ([]string, error) {
	found, err := videos(path)
	if err != nil {
		return nil, err
	}
	var untracked []string
	for _, v := range found {
		rel, _ := filepath.Rel(path, v)
		if _, err := run(time.Minute, path, "git", "ls-files", "--error-unmatch", "--", rel); err != nil {
			untracked = append(untracked, v)
		}
	}
	return untracked, nil
}

func (e *env) sweepSlots() {
	for _, s := range e.slots() {
		label := s.pool + "/" + s.name + " " + s.path
		if s.foreign {
			fmt.Fprintf(e.out, "skip slot %s: owned by %s (report only)\n", label, s.owner)
			continue
		}
		why, vids := e.slotVerdict(s)
		kind, destroy := "merged", []string{"destroy", s.path, "--yes"}
		if oldSlotKind(why) {
			idle, reason := e.oldSlotCheck(s)
			if reason != "" {
				fmt.Fprintf(e.out, "skip slot %s: %s (%s)\n", label, why, reason)
				continue
			}
			var err error
			if vids, err = untrackedVideos(s.path); err != nil {
				fmt.Fprintf(e.out, "skip slot %s: %s (videos unreadable)\n", label, why)
				continue
			}
			why, kind = "", fmt.Sprintf("%s, idle %s; archived first", why, idleText(idle))
			destroy = append(destroy, "--include-unlanded")
		}
		if why != "" {
			fmt.Fprintf(e.out, "skip slot %s: %s\n", label, why)
			continue
		}
		size := diskBytes(s.path)
		if !e.yes {
			note := ""
			if len(vids) > 0 {
				note = fmt.Sprintf(" [%d video(s) move to the archive first]", len(vids))
			}
			fmt.Fprintf(e.out, "would remove slot %s size=%s [%s]%s\n", label, human(size), kind, note)
			e.freed += size
			continue
		}
		if kind != "merged" {
			dest, branch, err := e.preserveSlot(s)
			if err != nil {
				fmt.Fprintf(e.out, "skip slot %s: could not archive its unlanded work: %v\n", label, err)
				continue
			}
			fmt.Fprintf(e.out, "archived slot pool=%s slot=%s branch=%s -> %s\n", s.pool, s.name, branch, dest)
		}
		if len(vids) > 0 {
			if err := archiveReady(e.settings.ArchiveDir); err != nil {
				fmt.Fprintf(e.out, "skip slot %s: holds an untracked video and %v\n", label, err)
				continue
			}
			videoDir := filepath.Join(e.settings.ArchiveDir, "videos", "treehouse", s.pool, s.name)
			moved := true
			for _, v := range vids {
				rel, _ := filepath.Rel(s.path, v)
				if err := moveFile(v, filepath.Join(videoDir, rel)); err != nil {
					fmt.Fprintf(e.out, "skip slot %s: could not move video %s: %v\n", label, v, err)
					moved = false
					break
				}
			}
			if !moved {
				continue
			}
		}
		out, err := run(10*time.Minute, "/", "treehouse", destroy...)
		if err != nil || exists(s.path) {
			lines := strings.Split(strings.TrimSpace(out), "\n")
			fmt.Fprintf(e.out, "skip slot %s: treehouse did not remove it: %s\n", label, strings.TrimSpace(lines[len(lines)-1]))
			continue
		}
		fmt.Fprintf(e.out, "removed slot %s size=%s\n", label, human(size))
		e.freed += size
	}
}

// ---- runner caches ----

// busyWorkDirs returns the work folders of runners that have a Runner.Worker.
// An error means it cannot be told which runner is busy.
func busyWorkDirs() ([]string, error) {
	out, err := run(30*time.Second, "/", "ps", "-axo", "comm=")
	if err != nil {
		return nil, fmt.Errorf("ps failed: %w", err)
	}
	var busy []string
	for _, line := range strings.Split(out, "\n") {
		p := strings.TrimSpace(line)
		if filepath.Base(p) != "Runner.Worker" {
			continue
		}
		if !filepath.IsAbs(p) {
			return nil, errors.New("a Runner.Worker of unknown location is running")
		}
		install := filepath.Dir(filepath.Dir(p))
		var cfg struct{ WorkFolder string }
		if data, err := os.ReadFile(filepath.Join(install, ".runner")); err == nil {
			_ = json.Unmarshal([]byte(strings.TrimPrefix(string(data), "\ufeff")), &cfg)
		}
		work := cfg.WorkFolder
		if work == "" {
			work = "_work"
		}
		if !filepath.IsAbs(work) {
			work = filepath.Join(install, work)
		}
		resolved, err := filepath.EvalSymlinks(work)
		if err != nil {
			return nil, fmt.Errorf("a Runner.Worker is running and %s cannot be resolved", work)
		}
		busy = append(busy, resolved)
	}
	return busy, nil
}

func findCaches(roots []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, root := range roots {
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		dirs := []string{resolved}
		// A root may hold links to the runners' work folders.
		list, _ := os.ReadDir(resolved)
		for _, d := range list {
			if d.Type()&fs.ModeSymlink != 0 {
				if r, err := filepath.EvalSymlinks(filepath.Join(resolved, d.Name())); err == nil {
					dirs = append(dirs, r)
				}
			}
		}
		for _, dir := range dirs {
			_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
				if err != nil || !d.IsDir() {
					return nil
				}
				switch d.Name() {
				case ".gocache", ".gomodcache":
					if !seen[p] {
						seen[p] = true
						out = append(out, p)
					}
					return fs.SkipDir
				case ".git", "node_modules":
					return fs.SkipDir
				}
				if rel, _ := filepath.Rel(dir, p); strings.Count(rel, "/") >= 6 {
					return fs.SkipDir
				}
				return nil
			})
		}
	}
	sort.Strings(out)
	return out
}

func (e *env) sweepCaches() {
	for _, c := range findCaches(e.settings.RunnerRoots) {
		if e.keep.Blocks(c) {
			fmt.Fprintf(e.out, "skip cache %s: kept by keep list\n", c)
			continue
		}
		// Checked again for each cache: a job can start during the sweep.
		busy, err := busyWorkDirs()
		if err != nil {
			fmt.Fprintf(e.out, "skip cache %s: %v\n", c, err)
			continue
		}
		running := false
		for _, work := range busy {
			running = running || under(c, work)
		}
		if running {
			fmt.Fprintf(e.out, "skip cache %s: its runner has a job running\n", c)
			continue
		}
		e.drop("cache", c, filepath.Join(e.settings.ArchiveDir, "videos", "caches", filepath.Base(filepath.Dir(c))+filepath.Base(c)))
	}
}

// ---- no-mistakes evidence ----

var runStatus = regexp.MustCompile(`(?m)^  status: (\S+)\s*$`)

// RunFinished reads "no-mistakes axi status --run <id>" and returns why the
// run's evidence must stay, or "" for a run that has ended.
func RunFinished(out, id string) string {
	if !strings.Contains(out, `id: "`+id+`"`) {
		return "no-mistakes does not report this run"
	}
	// The run block comes first; read the status that follows its id.
	m := runStatus.FindStringSubmatch(out[strings.Index(out, `id: "`+id+`"`):])
	if m == nil {
		return "no-mistakes reports no status"
	}
	switch m[1] {
	case "completed", "failed", "cancelled":
		return ""
	}
	return "run is " + m[1]
}

// newest is the latest modification time anywhere in the tree.
func newest(root string) (t time.Time) {
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil {
			if info, err := d.Info(); err == nil && info.ModTime().After(t) {
				t = info.ModTime()
			}
		}
		return nil
	})
	return t
}

func (e *env) sweepEvidence() {
	e.sweepRunDirs("run evidence", "run-evidence", e.settings.EvidenceDir, e.settings.EvidenceMaxAge, func(p, _ string) time.Time { return newest(p) })
}

// sweepRunDirs removes the per-run folders of one no-mistakes store that are
// older than the age limit, only for runs no-mistakes itself reports as ended.
func (e *env) sweepRunDirs(kind, videoKind, dir string, ageDays int, age func(path, id string) time.Time) {
	cutoff := time.Now().Add(-time.Duration(ageDays) * 24 * time.Hour)
	for _, id := range entries(dir) {
		path := filepath.Join(dir, id)
		if t := age(path, id); t.IsZero() || t.After(cutoff) {
			continue
		}
		if e.keep.Blocks(path) {
			fmt.Fprintf(e.out, "skip %s %s: kept by keep list\n", kind, path)
			continue
		}
		out, err := run(time.Minute, "/", "no-mistakes", "axi", "status", "--run", id)
		why := RunFinished(out, id)
		if err != nil {
			why = "no-mistakes could not confirm the run"
		}
		if why != "" {
			fmt.Fprintf(e.out, "skip %s %s: %s\n", kind, path, why)
			continue
		}
		e.drop(kind, path, filepath.Join(e.settings.ArchiveDir, "videos", videoKind, id))
	}
}

// ---- finished tasks' data folders ----

func (e *env) sweepData() {
	for _, id := range entries(e.data) {
		if why := e.tasks.Unfinished(id); why != "" {
			fmt.Fprintf(e.out, "skip evidence %s: %s\n", id, why)
			continue
		}
		if live := e.tasks.ReferencedByLive(id); live != "" {
			fmt.Fprintf(e.out, "skip evidence %s: referenced by the brief of live task %s\n", id, live)
			continue
		}
		dir := filepath.Join(e.data, id)
		plan, vids, err := packPlan(dir, e.keep)
		if err != nil {
			fmt.Fprintf(e.out, "skip evidence %s: %v\n", id, err)
			continue
		}
		if !hasContent(plan) && len(vids) == 0 {
			continue
		}
		var size int64
		for _, p := range plan {
			if !p.info.IsDir() {
				size += diskBytes(filepath.Join(dir, p.rel))
			}
		}
		for _, v := range vids {
			size += diskBytes(filepath.Join(dir, v))
		}
		if !e.yes {
			fmt.Fprintf(e.out, "would archive evidence %s entries=%d videos=%d size=%s\n", id, len(plan), len(vids), human(size))
			e.freed += size
			continue
		}
		freed, note, err := e.archiveData(id, dir, plan, vids)
		e.freed += freed
		if err != nil {
			fmt.Fprintf(e.out, "skip evidence %s: %v\n", id, err)
			continue
		}
		fmt.Fprintf(e.out, "archived evidence %s %s size=%s\n", id, note, human(freed))
	}
}

func (e *env) archiveData(id, dir string, plan []packEntry, vids []string) (freed int64, note string, err error) {
	if err := archiveReady(e.settings.ArchiveDir); err != nil {
		return 0, "", err
	}
	var notes []string
	if hasContent(plan) {
		base := filepath.Join(e.settings.ArchiveDir, "data")
		if err := os.MkdirAll(base, 0o755); err != nil {
			return 0, "", err
		}
		dst := freeName(filepath.Join(base, id), ".tar")
		partial := dst + ".partial"
		defer os.Remove(partial)
		if err := writeTar(partial, dir, plan); err != nil {
			return 0, "", fmt.Errorf("archive not written: %w", err)
		}
		if err := verifyTar(partial, plan); err != nil {
			return 0, "", fmt.Errorf("archive did not verify: %w", err)
		}
		if err := os.Rename(partial, dst); err != nil {
			return 0, "", err
		}
		notes = append(notes, "to "+dst)
	}
	// Videos are moved, never packed or deleted.
	videoDir := filepath.Join(e.settings.ArchiveDir, "videos", "data", id)
	for _, v := range vids {
		src := filepath.Join(dir, v)
		size := diskBytes(src)
		if err := moveFile(src, filepath.Join(videoDir, v)); err != nil {
			return freed, "", fmt.Errorf("could not move video %s: %w", v, err)
		}
		freed += size
	}
	if len(vids) > 0 {
		notes = append(notes, fmt.Sprintf("videos=%d to %s", len(vids), videoDir))
	}
	if exists(filepath.Join(e.state, id+".meta")) {
		return freed, "", errors.New("task became live, originals kept")
	}
	// Folders that held only videos are packed entries too, so they go here.
	n, left := removePacked(dir, plan)
	if left > 0 {
		notes = append(notes, fmt.Sprintf("kept=%d changed", left))
	}
	return freed + n, strings.Join(notes, " "), nil
}

// ---- build output inside the archive ----

// BuildOutput names simulator and build output folders.
func BuildOutput(name string) bool {
	n := strings.ToLower(name)
	return n == "build" || strings.HasPrefix(n, "simbuild") || strings.HasPrefix(n, "deriveddata")
}

// taskFolders lists the archive's folders that belong to a finished task.
func (e *env) taskFolders() (out []string) {
	var dirs []string
	for _, name := range entries(e.settings.ArchiveDir) {
		p := filepath.Join(e.settings.ArchiveDir, name)
		if name == "data" || strings.HasPrefix(name, "data-") {
			for _, sub := range entries(p) {
				dirs = append(dirs, filepath.Join(p, sub))
			}
		} else if name != "videos" {
			dirs = append(dirs, p)
		}
	}
	for _, d := range dirs {
		if e.tasks.Unfinished(filepath.Base(d)) == "" {
			out = append(out, d)
		}
	}
	return out
}

func (e *env) sweepBuilds() {
	if e.settings.ArchiveDir == "" || !exists(e.settings.ArchiveDir) {
		return
	}
	for _, folder := range e.taskFolders() {
		_ = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() || p == folder {
				return nil
			}
			if !BuildOutput(d.Name()) {
				return nil
			}
			switch {
			case e.keep.Blocks(p):
				fmt.Fprintf(e.out, "skip build output %s: kept by keep list\n", p)
			case !e.builds:
				fmt.Fprintf(e.out, "offer build output %s size=%s (remove with --archive-builds --yes)\n", p, human(diskBytes(p)))
			default:
				rel, _ := filepath.Rel(e.settings.ArchiveDir, p)
				e.drop("build output", p, filepath.Join(e.settings.ArchiveDir, "videos", "builds", rel))
			}
			return fs.SkipDir
		})
	}
}
