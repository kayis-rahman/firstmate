// Package devinconfig writes a private Devin worker config, preserving user
// settings and hooks. It is the Go twin of bin/fm-devin-config.sh, whose
// header owns the contract.
package devinconfig

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Help is the shell script's --help text.
const Help = `Write a private Devin worker config, preserving user settings and hooks.
Usage: fm-devin-config.sh <state-dir> <task-id> <busy-gen> [<user-config>]
The default source is ~/.config/devin/config.json (Devin's --config default).
An absent source starts from {}; unreadable or malformed sources refuse.
Output: <state-dir>/<task-id>.devin-config.json, mode 600, atomically replaced.
No project or user config is edited. fm-control-lib.sh owns retirement.
read_config_from.claude=false is forced for every worker,
because Devin otherwise runs every Claude Code hook it finds (~/.claude and
the project's .claude/settings*.json), including Herdr's hook that reports
the pane as a Claude agent; it also drops Devin's CLAUDE.md, .claude/skills,
and Claude MCP imports, while AGENTS.md and .agents/skills still load.
attribution=false is forced too, because Devin otherwise adds a
Co-Authored-By: Devin trailer and a Generated with Devin line to commits
and PRs, unless FM_KEEP_AI_TRAILERS=1 (fm-spawn sets it when the home has
config/keep-ai-trailers); then the source's attribution setting is kept.
UserPromptSubmit opens a turn; Stop and SessionEnd close it. Devin 3000.11.1
emits no Stop on double-Escape cancellation, so fm-control invalidates its
state to unknown after delivering that interrupt, never fabricating idle.
Turn-end touches follow a successful generation-bound apply; events
rejected as stale emit no notification.
`

// quote is the shell script's quote(): single-quote a string for sh.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

func validID(id string) bool {
	if id == "" {
		return false
	}
	for _, c := range []byte(id) {
		ok := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func hook(cmd string) *value {
	h := newObject()
	h.set("type", str("command"))
	h.set("command", str(cmd))
	h.set("timeout", num("10"))
	w := newObject()
	w.set("hooks", &value{k: kArray, arr: []*value{h}})
	return w
}

// jqError is a runtime error jq would raise (exit 5).
type jqError string

func (e jqError) Error() string { return string(e) }

func cannotAdd(a, b *value) error {
	return jqError(fmt.Sprintf("%s and %s cannot be added", truncDump(a), truncDump(b)))
}

func claudeFalse() *value {
	o := newObject()
	o.set("claude", boolean(false))
	return o
}

// transform applies the jq program of the shell script to the slurped inputs.
func transform(docs []*value, keep string, submit, stop, end string) (*value, error) {
	var cfg *value
	switch len(docs) {
	case 0:
		cfg = newObject()
	case 1:
		cfg = docs[0]
	default:
		return nil, jqError("expected one config object")
	}
	if cfg.k != kObject {
		return nil, jqError("expected config object")
	}
	if keep != "1" {
		cfg.set("attribution", boolean(false))
	}
	rc := cfg.get("read_config_from")
	merged := newObject()
	if !rc.falsy() {
		if rc.k != kObject {
			return nil, cannotAdd(rc, claudeFalse())
		}
		merged = rc
	}
	merged.set("claude", boolean(false))
	cfg.set("read_config_from", merged)
	hooks := cfg.get("hooks")
	if hooks.falsy() {
		hooks = newObject()
	}
	cfg.set("hooks", hooks)
	if hooks.k != kObject {
		return nil, jqError(fmt.Sprintf("Cannot index %s with string %q", typeName(hooks), "UserPromptSubmit"))
	}
	for _, h := range []struct{ name, cmd string }{{"UserPromptSubmit", submit}, {"Stop", stop}, {"SessionEnd", end}} {
		cur := hooks.get(h.name)
		list := &value{k: kArray}
		if !cur.falsy() {
			if cur.k != kArray {
				return nil, cannotAdd(cur, &value{k: kArray, arr: []*value{hook(h.cmd)}})
			}
			list.arr = append(list.arr, cur.arr...)
		}
		list.arr = append(list.arr, hook(h.cmd))
		hooks.set(h.name, list)
	}
	return cfg, nil
}

// Run is fm-devin-config.sh. scriptDir is the bin/ directory holding
// fm-busy-event.sh, home is the caller's HOME and keep the value of
// FM_KEEP_AI_TRAILERS (empty when unset).
func Run(args []string, scriptDir, home, keep string, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		io.WriteString(stdout, Help)
		return 0
	}
	required := []string{"state directory required", "task id required", "busy generation required"}
	for i, msg := range required {
		if len(args) <= i || args[i] == "" {
			fmt.Fprintf(stderr, "%s/fm-devin-config.sh: %d: %s\n", scriptDir, i+1, msg)
			return 1
		}
	}
	state, id, gen := args[0], args[1], args[2]
	source := home + "/.config/devin/config.json"
	if len(args) > 3 && args[3] != "" {
		source = args[3]
	}
	if keep == "" {
		keep = "0"
	}
	if !validID(id) {
		fmt.Fprintln(stderr, "error: invalid task id")
		return 1
	}
	if fi, err := os.Stat(state); err != nil || !fi.IsDir() {
		fmt.Fprintln(stderr, "error: state directory missing")
		return 1
	}
	abs, err := filepath.Abs(state)
	if err == nil {
		abs, err = filepath.EvalSymlinks(abs)
	}
	if err != nil {
		fmt.Fprintf(stderr, "cd: %v\n", err)
		return 1
	}
	state = abs
	prefix := quote(scriptDir+"/fm-busy-event.sh") + " apply " + quote(state) + " " + quote(id)
	suffix := "--gen " + quote(gen) + " --source devin-hook"
	submit := prefix + " busy " + suffix + " --event user-prompt-submit >/dev/null 2>&1 || true"
	stop := prefix + " idle " + suffix + " --event stop >/dev/null 2>&1 && touch " + quote(state+"/"+id+".turn-ended") + "; true"
	end := prefix + " idle " + suffix + " --event session-end >/dev/null 2>&1 || true"

	if _, err := os.Lstat(source); err != nil {
		source = "/dev/null"
	}
	data, err := os.ReadFile(source)
	if err != nil {
		if pe, ok := err.(*os.PathError); ok && pe.Err == syscall.EISDIR {
			// jq reads a directory as empty input and then exits 2 without a message.
			return 2
		}
		fmt.Fprintf(stderr, "jq: error: Could not open file %s: %s\n", source, errText(err))
		return 2
	}
	docs, err := parseAll(data)
	if err != nil {
		if pe, ok := err.(*perr); ok {
			line, col := lineCol(data, pe.off)
			if pe.eof {
				fmt.Fprintf(stderr, "jq: parse error: %s at EOF at line %d, column %d\n", pe.msg, line, col)
			} else {
				fmt.Fprintf(stderr, "jq: parse error: %s at line %d, column %d\n", pe.msg, line, col)
			}
		} else {
			fmt.Fprintf(stderr, "jq: parse error: %v\n", err)
		}
		return 5
	}
	cfg, err := transform(docs, keep, submit, stop, end)
	if err != nil {
		fmt.Fprintf(stderr, "jq: error (at %s:%d): %v\n", source, bytes.Count(data, []byte("\n")), err)
		return 5
	}
	var sb strings.Builder
	render(&sb, cfg, 0)
	sb.WriteByte('\n')

	tmp, err := os.CreateTemp(state, "."+id+".devin-config.")
	if err != nil {
		fmt.Fprintf(stderr, "mktemp: mkstemp failed on %s/.%s.devin-config.XXXXXX: %s\n", state, id, errText(err))
		return 1
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err == nil {
		_, err = tmp.WriteString(sb.String())
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		fmt.Fprintf(stderr, "fm-devin-config.sh: write: %v\n", err)
		return 1
	}
	if err := os.Rename(tmp.Name(), state+"/"+id+".devin-config.json"); err != nil {
		fmt.Fprintf(stderr, "mv: %v\n", err)
		return 1
	}
	return 0
}

func lineCol(b []byte, off int) (int, int) {
	if off > len(b) {
		off = len(b)
	}
	head := b[:off]
	return bytes.Count(head, []byte("\n")) + 1, off - (bytes.LastIndexByte(head, '\n') + 1)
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
