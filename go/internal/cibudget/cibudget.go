// Package cibudget is the Go twin of bin/fm-ci-budget-warn.sh, whose header owns
// the contract: warn when a CI lane's measured command time reaches the
// healthy 20-minute budget, and never fail the job.
package cibudget

import (
	"fmt"
	"io"
	"io/fs"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const budgetMS = 1200000

// Help is the usage text the shell prints for --help.
const Help = `fm-ci-budget-warn.sh - emit a warning when a CI lane's measured command time
crosses the healthy ~20-minute budget. Never fails the job.

The timing-aggregate CI job runs this after combining per-lane timing JSON
and any lint telemetry sidecars. duration_ms and lint wall_seconds are the
test or lint command's own elapsed time, not the GitHub Actions job wall.
A value at or above 20 minutes prints a GitHub warning annotation (and a
plain warning line for local tests). Shorter lanes stay silent. Missing
inputs print a warning and still exit 0.

Usage:
  fm-ci-budget-warn.sh <aggregate.json> [lint-telemetry-dir]
  fm-ci-budget-warn.sh --help

Exit status: 0 always except usage errors (2).
`

type runner struct {
	stdout, stderr io.Writer
	githubActions  bool
}

func (r *runner) warn(msg string) {
	if r.githubActions {
		fmt.Fprintf(r.stdout, "::warning title=CI budget::%s\n", msg)
	}
	fmt.Fprintf(r.stderr, "fm-ci-budget-warn: warning: %s\n", msg)
}

func die(stderr io.Writer, msg string) int {
	fmt.Fprintf(stderr, "fm-ci-budget-warn: %s\n", msg)
	return 2
}

// Run is fm-ci-budget-warn.sh; githubActions is GITHUB_ACTIONS=="true".
func Run(args []string, githubActions bool, stdout, stderr io.Writer) int {
	var aggregate, lintDir string
loop:
	for len(args) > 0 {
		a := args[0]
		switch {
		case a == "--help" || a == "-h":
			io.WriteString(stderr, Help)
			return 0
		case a == "--":
			break loop
		case strings.HasPrefix(a, "-"):
			return die(stderr, "unknown argument: "+a)
		default:
			if aggregate == "" {
				aggregate = a
			} else if lintDir == "" {
				lintDir = a
			} else {
				return die(stderr, "unexpected argument: "+a)
			}
			args = args[1:]
		}
	}
	if aggregate == "" {
		return die(stderr, "need an aggregate timing JSON (see --help)")
	}
	r := &runner{stdout: stdout, stderr: stderr, githubActions: githubActions}
	if fi, err := os.Stat(aggregate); err != nil || !fi.Mode().IsRegular() {
		r.warn("no aggregate timing JSON at " + aggregate + "; skipped the 20-minute budget check")
		return 0
	}
	out, ok := laneReport(aggregate)
	if !ok {
		return die(stderr, "failed to parse "+aggregate)
	}
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		kind, selection, duration := readFields(line)
		if kind == "" {
			continue
		}
		switch kind {
		case "UNREADABLE":
			r.warn("could not parse " + aggregate + "; skipped the 20-minute budget check")
		case "LANE":
			selection = strings.TrimPrefix(selection, "lane=")
			if i := strings.Index(selection, ";"); i >= 0 {
				selection = selection[:i]
			}
			r.warn("lane " + selection + " command time was " + minutes(duration) + " minutes, above the 20-minute healthy budget")
		}
	}
	if lintDir != "" {
		if fi, err := os.Stat(lintDir); err == nil && fi.IsDir() {
			return r.lint(lintDir)
		}
	}
	return 0
}

// laneReport reproduces the script's embedded Python: it returns the text the
// script wrote to stdout and false when the script would have crashed.
func laneReport(path string) (string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "UNREADABLE\t" + err.Error() + "\n", true
	}
	if !utf8.Valid(raw) {
		return "", false
	}
	text := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
	doc, err := parsePyJSON(text)
	if err != nil || strings.HasPrefix(text, "\xef\xbb\xbf") {
		return "UNREADABLE\t" + "invalid JSON" + "\n", true
	}
	root, isDict := doc.(*pyDict)
	if !isDict {
		return "", false
	}
	lanes := root.get("lanes")
	if !truthy(lanes) {
		return "", true
	}
	var items []any
	switch x := lanes.(type) {
	case []any:
		items = x
	case *pyDict:
		for _, k := range x.keys {
			items = append(items, k)
		}
	default:
		return "", false
	}
	var sb strings.Builder
	for _, item := range items {
		lane, isDict := item.(*pyDict)
		if !isDict {
			return "", false
		}
		var summary *pyDict
		if sv := lane.get("summary"); truthy(sv) {
			if summary, isDict = sv.(*pyDict); !isDict {
				return "", false
			}
		} else {
			summary = &pyDict{m: map[string]any{}}
		}
		dv := summary.get("duration_ms")
		if !truthy(dv) {
			dv = big.NewInt(0)
		}
		duration, res := pyInt(dv)
		if res == intFatal {
			return "", false
		}
		if res == intSkip || duration.Cmp(big.NewInt(budgetMS)) < 0 {
			continue
		}
		sel := lane.get("selection")
		if !truthy(sel) {
			sel = lane.get("path")
		}
		if !truthy(sel) {
			sel = "unknown lane"
		}
		sb.WriteString("LANE\t" + pyStr(sel) + "\t" + duration.String() + "\n")
	}
	return sb.String(), true
}

// readFields is bash's read -r kind selection duration with IFS set to a tab.
func readFields(line string) (kind, selection, duration string) {
	s := strings.TrimLeft(line, "\t")
	next := func() string {
		i := strings.IndexByte(s, '\t')
		if i < 0 {
			f := s
			s = ""
			return f
		}
		f := s[:i]
		s = strings.TrimLeft(s[i:], "\t")
		return f
	}
	kind = next()
	selection = next()
	duration = strings.TrimRight(s, "\t")
	return
}

// awkNum is awk's string-to-number conversion: the longest numeric prefix.
func awkNum(s string) float64 {
	s = strings.TrimLeft(s, " \t\n\v\f\r")
	end := 0
	seenDigit, seenDot := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			seenDigit = true
			end = i + 1
		case (c == '+' || c == '-') && i == 0:
		case c == '.' && !seenDot:
			seenDot = true
			if seenDigit {
				end = i + 1
			}
		case (c == 'e' || c == 'E') && seenDigit:
			j := i + 1
			if j < len(s) && (s[j] == '+' || s[j] == '-') {
				j++
			}
			if j < len(s) && s[j] >= '0' && s[j] <= '9' {
				for j < len(s) && s[j] >= '0' && s[j] <= '9' {
					j++
				}
				end = j
			}
			i = len(s)
		default:
			i = len(s)
		}
	}
	if !seenDigit {
		return 0
	}
	f, _ := strconv.ParseFloat(s[:end], 64)
	return f
}

func minutes(ms string) string {
	return strconv.FormatFloat(awkNum(ms)/60000, 'f', 1, 64)
}

// lint warns for slow lint partitions. Like the shell's set -e around its awk
// reads, an unreadable telemetry file ends the run with awk's status 2.
func (r *runner) lint(dir string) int {
	var files []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			fmt.Fprintf(r.stderr, "find: %s: Permission denied\n", p)
			return nil
		}
		name := d.Name()
		if d.Type().IsRegular() && strings.HasSuffix(name, ".tsv") && !strings.HasSuffix(name, ".roots.tsv") {
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintf(r.stderr, "awk: can't open file %s\n source line number 1\n", f)
			return 2
		}
		wall, partition := firstField(string(b), "wall_seconds"), firstField(string(b), "partition")
		if wall == "" || strings.Trim(wall, "0123456789.") != "" {
			continue
		}
		v := math.Trunc(awkNum(wall) * 1000)
		wallMS := int64(math.MaxInt64)
		if v < math.MaxInt64 {
			wallMS = int64(v)
		}
		if wallMS >= budgetMS {
			if partition == "" {
				partition = "unknown"
			}
			r.warn("lint partition " + partition + " command time was " + minutes(strconv.FormatInt(wallMS, 10)) + " minutes, above the 20-minute healthy budget")
		}
	}
	return 0
}

// firstField is awk -F '\t' '$1 == key { print $2; exit }'.
func firstField(text, key string) string {
	for _, line := range strings.Split(text, "\n") {
		f := strings.Split(line, "\t")
		if f[0] == key {
			if len(f) > 1 {
				return f[1]
			}
			return ""
		}
	}
	return ""
}
