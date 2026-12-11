// Package hygiene reports disk pressure and removes finished-work leftovers for
// a firstmate home. go/cmd/fm-hygiene/main.go owns the operator contract.
package hygiene

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Threshold is one config/disk-thresholds entry.
type Threshold struct {
	Mount string
	GB    int64
}

// Settings is config/hygiene plus its defaults.
type Settings struct {
	RunnerRoots    []string
	ArchiveDir     string
	EvidenceDir    string
	EvidenceMaxAge int    // days
	ScratchRoot    string // worker scratch parent; "" means the per-user default
	ScratchIdleMin int    // a scratch folder changed within this many minutes is live
	TmpRoot        string // shared temp folder holding stray build folders; "" means /private/tmp (macOS) or /tmp
	DerivedDataDir string // Xcode DerivedData
	WorktreesDir   string // no-mistakes run copies

	LogsDir     string // no-mistakes run logs
	EvalDir     string // no-mistakes eval cases and pools
	HistoryDir  string // where agent history is archived (the Pi share)
	ProjectRoot string // folder of project clones; "" means <firstmate home>/projects

	RunnerDiagMaxAge int // days a runner _diag log is kept
	LogsMaxAge       int // days no-mistakes run logs are kept
	EvalMaxAge       int // days no-mistakes eval folders are kept
	HistoryMaxAge    int // days Claude and Codex history stays local
	AgyHistoryMaxAge int // days Antigravity history stays local

	SimulatorKeep     []string // iOS simulator devices erased instead of deleted
	SimulatorBudgetGB int      // CoreSimulator size the report compares against
	HeavySlotWaitMin  int      // minutes a sweep under the disk alarm queues for the heavy-job slot; 0 never queues
	ReserveFile       string   // emergency reserve; "" means <state>/disk-reserve
	ReserveGB         float64  // 0 means no reserve
	EmergencyPause    bool     // stop test processes under the emergency level
}

var digits = regexp.MustCompile(`^[0-9]+$`)

// splitLast splits "mount with spaces 15" into mount and last token.
func splitLast(rest string) (string, string) {
	i := strings.LastIndexAny(rest, " \t")
	if i < 0 {
		return "", rest
	}
	return strings.TrimRight(rest[:i], " \t"), rest[i+1:]
}

func unquote(m string) string {
	for _, q := range []string{`"`, "'"} {
		m = strings.TrimSuffix(strings.TrimPrefix(m, q), q)
	}
	return strings.ReplaceAll(m, `\ `, " ")
}

// ParseThresholds reads config/disk-thresholds with its compatibility forms.
// alarm is the internal disk default (bin/fm-disk-limits-lib.sh owns it: the
// spawn floor plus the kept minimum), used when the file is absent, has no
// internal line, or says "internal auto".
func ParseThresholds(path string, alarm int64) []Threshold {
	data, err := os.ReadFile(path)
	if err != nil {
		return []Threshold{{"/", alarm}, {"/Volumes/Mac Extended", 5}}
	}
	var out []Threshold
	add := func(mount, gb string) {
		n, err := strconv.ParseInt(gb, 10, 64)
		if mount != "" && digits.MatchString(gb) && err == nil {
			out = append(out, Threshold{mount, n})
		}
	}
	for _, line := range strings.Split(string(data), "\n") {
		line, _, _ = strings.Cut(line, "#")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		first, rest := line, ""
		if i := strings.IndexAny(line, " \t"); i >= 0 {
			first, rest = line[:i], strings.TrimSpace(line[i:])
		}
		mount, gb := splitLast(rest)
		mount = unquote(mount)
		switch first {
		case "internal":
			if rest == "auto" {
				out = append(out, Threshold{"/", alarm})
				continue
			}
			if mount == "" {
				mount = "/"
			}
			add(mount, gb)
		case "external", "external-volumes", "external-volumes:", "external_volumes", "external_volumes:":
			add(mount, gb)
		case "internal-threshold-gb", "internal_threshold_gb":
			add("/", rest)
		default:
			if strings.HasPrefix(first, "/") {
				add(first, rest)
			}
		}
	}
	if len(out) == 0 {
		out = []Threshold{{"/", alarm}}
	}
	return out
}

func expandHome(p, home string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		p = home + p[1:]
	}
	return filepath.Clean(p)
}

// configLines returns the non-empty, non-comment lines of an optional file.
func configLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out, sc.Err()
}

// LoadSettings reads config/hygiene. Any line it cannot understand is an error,
// so a typo never silently falls back to a default that removes something else.
func LoadSettings(path, home, nmHome string) (Settings, error) {
	if nmHome == "" {
		nmHome = filepath.Join(home, ".no-mistakes")
	}
	s := Settings{
		ArchiveDir:     "/Volumes/Mac Extd/firstmate-archive",
		EvidenceDir:    filepath.Join(nmHome, "evidence"),
		EvidenceMaxAge: 2,
		ScratchIdleMin: 120,
		DerivedDataDir: filepath.Join(home, "Library", "Developer", "Xcode", "DerivedData"),
		WorktreesDir:   filepath.Join(nmHome, "worktrees"),

		LogsDir:          filepath.Join(nmHome, "logs"),
		EvalDir:          filepath.Join(nmHome, "eval"),
		HistoryDir:       "/Volumes/piworm/firstmate-history-archive",
		RunnerDiagMaxAge: 7,
		LogsMaxAge:       7,
		EvalMaxAge:       14,
		HistoryMaxAge:    14,
		AgyHistoryMaxAge: 7,

		SimulatorBudgetGB: 8,
		HeavySlotWaitMin:  10,
	}
	reserveSet := false
	days := map[string]*int{
		"evidence-max-age-days":            &s.EvidenceMaxAge,
		"scratch-idle-minutes":             &s.ScratchIdleMin,
		"runner-diag-max-age-days":         &s.RunnerDiagMaxAge,
		"no-mistakes-logs-max-age-days":    &s.LogsMaxAge,
		"no-mistakes-eval-max-age-days":    &s.EvalMaxAge,
		"history-max-age-days":             &s.HistoryMaxAge,
		"antigravity-history-max-age-days": &s.AgyHistoryMaxAge,
		"simulator-budget-gb":              &s.SimulatorBudgetGB,
		"heavy-slot-wait-minutes":          &s.HeavySlotWaitMin,
	}
	lines, err := configLines(path)
	if err != nil {
		return s, err
	}
	for _, line := range lines {
		key, val := line, ""
		if i := strings.IndexAny(line, " \t"); i >= 0 {
			key, val = line[:i], unquote(strings.TrimSpace(line[i:]))
		}
		if dst, ok := days[key]; ok {
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return s, fmt.Errorf("%s: invalid line: %s", path, line)
			}
			*dst = n
			continue
		}
		bad := fmt.Errorf("%s: invalid line: %s", path, line)
		switch key {
		case "simulator-keep":
			if val == "" {
				return s, bad
			}
			s.SimulatorKeep = append(s.SimulatorKeep, val)
			continue
		case "reserve-gb":
			n, err := strconv.ParseFloat(val, 64)
			if err != nil || !(n >= 0 && n <= 1000) {
				return s, bad
			}
			s.ReserveGB, reserveSet = n, true
			continue
		case "emergency-pause":
			if val != "yes" && val != "no" {
				return s, bad
			}
			s.EmergencyPause = val == "yes"
			continue
		}
		p := expandHome(val, home)
		if val == "" || !filepath.IsAbs(p) {
			return s, fmt.Errorf("%s: invalid line: %s", path, line)
		}
		switch key {
		case "runner-work-root":
			s.RunnerRoots = append(s.RunnerRoots, p)
		case "archive-dir":
			s.ArchiveDir = p
		case "evidence-dir":
			s.EvidenceDir = p
		case "scratch-root":
			s.ScratchRoot = p
		case "tmp-root":
			s.TmpRoot = p
		case "derived-data-dir":
			s.DerivedDataDir = p
		case "no-mistakes-worktrees-dir":
			s.WorktreesDir = p
		case "no-mistakes-logs-dir":
			s.LogsDir = p
		case "no-mistakes-eval-dir":
			s.EvalDir = p
		case "history-dir":
			s.HistoryDir = p
		case "project-root":
			s.ProjectRoot = p
		case "reserve-file":
			s.ReserveFile = p
		default:
			return s, fmt.Errorf("%s: unknown setting: %s", path, key)
		}
	}
	if s.ReserveFile != "" && !reserveSet {
		s.ReserveGB = 2
	}
	if len(s.SimulatorKeep) == 0 {
		s.SimulatorKeep = []string{"iPhone 18 Pro", "iPhone 17"}
	}
	if len(s.RunnerRoots) == 0 {
		s.RunnerRoots = []string{"/Volumes/Mac Extd/actions-runner-work"}
		local, _ := filepath.Glob(filepath.Join(home, "actions-runner*", "_work"))
		s.RunnerRoots = append(s.RunnerRoots, local...)
	}
	return s, nil
}

// KeepList is config/hygiene-keep: paths the sweep never touches.
type KeepList []string

// LoadKeepList reads one absolute (or ~/) path per line.
func LoadKeepList(path, home string) (KeepList, error) {
	lines, err := configLines(path)
	if err != nil {
		return nil, err
	}
	var k KeepList
	for _, line := range lines {
		p := expandHome(unquote(line), home)
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("%s: not an absolute path: %s", path, line)
		}
		k = append(k, p)
		if r, err := filepath.EvalSymlinks(p); err == nil && r != p {
			k = append(k, r)
		}
	}
	return k, nil
}

// under reports whether p is dir or inside it. Case is folded because the
// default macOS filesystems and exFAT ignore it, and over-protecting is safe.
func under(p, dir string) bool {
	p, dir = strings.ToLower(filepath.Clean(p)), strings.ToLower(filepath.Clean(dir))
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

func spellings(p string) []string {
	if r, err := filepath.EvalSymlinks(p); err == nil && r != p {
		return []string{p, r}
	}
	return []string{p}
}

// simulator reports a path that belongs to simulator devices or runtimes.
func simulator(p string) bool {
	for _, part := range strings.Split(strings.ToLower(p), "/") {
		if part == "coresimulator" || part == "xctestdevices" {
			return true
		}
	}
	return false
}

// Covers reports that p itself is kept (it is, or is inside, a kept path).
func (k KeepList) Covers(p string) bool {
	for _, s := range spellings(p) {
		if simulator(s) {
			return true
		}
		for _, kept := range k {
			if under(s, kept) {
				return true
			}
		}
	}
	return false
}

// Blocks reports that removing the tree at p would touch something kept.
func (k KeepList) Blocks(p string) bool {
	if k.Covers(p) {
		return true
	}
	for _, s := range spellings(p) {
		for _, kept := range k {
			if under(kept, s) {
				return true
			}
		}
	}
	return false
}
