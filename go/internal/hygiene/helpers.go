package hygiene

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ---- leaked helper processes: godot-mcp helpers whose agent session is gone ----

// helperMinAge is how old an MCP helper must be before it can count as leaked.
const helperMinAge = 24 * time.Hour

var (
	// the npm launcher: "npm exec @coding-solo/godot-mcp".
	npmExecMCP = regexp.MustCompile(`^(?:\S*/)?npm exec\s+(?:-\S+\s+)*@coding-solo/godot-mcp(?:\s|$)`)
	// what the launcher starts: a shell or node running the package's binary.
	shMCP   = regexp.MustCompile(`^(?:\S*/)?sh -c \S*godot-mcp\S*$`)
	nodeMCP = regexp.MustCompile(`^(?:\S*/)?node\s.*(?:/_npx/|/node_modules/).*godot-mcp`)

	// agentNames are the executables (or scripts) of the agent harnesses a
	// helper's session can run in.
	agentNames = map[string]bool{
		"claude": true, "codex": true, "opencode": true, "pi": true, "pi-signed": true, "grok": true,
		"kimi": true, "cursor": true, "cursor-agent": true, "omp": true, "agy": true, "antigravity": true,
		"gemini": true, "muse": true, "rovo": true, "devin": true, "commandcode": true, "cmd": true,
		"polytoken": true, "cortex": true, "kiro": true, "hermes": true, "abacusai": true,
		"tmux": true, "screen": true, "sshd": true,
	}
)

// IsMCPHelper reports the npm exec godot-mcp launcher or the sh or node process
// it starts.
func IsMCPHelper(cmd string) bool {
	return npmExecMCP.MatchString(cmd) || shMCP.MatchString(cmd) || nodeMCP.MatchString(cmd)
}

// hostOf says what makes a process a live parent for a helper: an agent
// harness, a terminal multiplexer, a macOS app, or a firstmate process. "" when
// it is none of those.
func hostOf(cmd string) string {
	if strings.Contains(cmd, ".app/Contents/") {
		return "an app"
	}
	// An agent is named before any path in its arguments that mentions firstmate.
	for i, f := range strings.Fields(cmd) {
		if i >= 3 {
			break
		}
		base := strings.TrimSuffix(filepath.Base(f), ":")
		base = strings.TrimSuffix(base, filepath.Ext(base))
		if agentNames[base] {
			return base
		}
		if strings.HasPrefix(base, "fm-") {
			return "a firstmate process"
		}
	}
	if strings.Contains(cmd, "firstmate") || strings.Contains(cmd, "no-mistakes") || strings.Contains(cmd, "go-pilot") {
		return "a firstmate process"
	}
	return ""
}

type keptHelper struct {
	proc psProc
	why  string
}

// LeakedHelpers splits the MCP helpers older than minAge into the leaked ones
// (no live agent, app, multiplexer, or firstmate process anywhere above them)
// and the ones that stay, with why. A helper parented to process 1, or to a
// process that no longer exists, is leaked. self is never reaped.
func LeakedHelpers(procs []psProc, minAge time.Duration, self int) (reap []psProc, kept []keptHelper) {
	byPID := map[int]psProc{}
	for _, p := range procs {
		byPID[p.pid] = p
	}
	for _, p := range procs {
		if p.pid == self || p.age < minAge || !IsMCPHelper(p.cmd) {
			continue
		}
		if parent, ok := byPID[p.ppid]; ok && p.ppid > 1 && !npmExecMCP.MatchString(p.cmd) && !IsMCPHelper(parent.cmd) {
			continue // a godot-mcp binary run by hand, not started by the launcher
		}
		why := ""
		seen := map[int]bool{p.pid: true}
		for pp := p.ppid; pp > 1 && !seen[pp] && why == ""; {
			seen[pp] = true
			a, ok := byPID[pp]
			if !ok {
				break
			}
			if pp == self {
				why = "the sweep runs under it"
			} else if !IsMCPHelper(a.cmd) {
				if h := hostOf(a.cmd); h != "" {
					why = "its parent session is alive (" + h + " pid " + fmt.Sprint(a.pid) + ")"
				}
			}
			pp = a.ppid
		}
		if why != "" {
			kept = append(kept, keptHelper{p, why})
			continue
		}
		reap = append(reap, p)
	}
	sort.Slice(reap, func(i, j int) bool { return reap[i].pid < reap[j].pid })
	return reap, kept
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// sweepLeakedHelpers stops MCP helper processes older than 24 hours whose agent
// session is gone, with SIGTERM only. A helper whose parent session is alive,
// and every agent, watcher, and worker process, is left alone.
func (e *env) sweepLeakedHelpers() {
	procs, err := listProcs()
	if err != nil {
		fmt.Fprintf(e.out, "skip leaked helpers: %v\n", err)
		return
	}
	reap, kept := LeakedHelpers(procs, helperMinAge, selfPID())
	for _, k := range kept {
		fmt.Fprintf(e.out, "skip helper pid=%d age=%s: %s\n", k.proc.pid, k.proc.age.Round(time.Minute), k.why)
	}
	for _, p := range reap {
		label := fmt.Sprintf("leaked helper pid=%d age=%s [%s]", p.pid, p.age.Round(time.Minute), clip(p.cmd, 90))
		if e.keep.Covers(p.cmd) {
			fmt.Fprintf(e.out, "skip %s: kept by keep list\n", label)
			continue
		}
		if !e.yes {
			fmt.Fprintf(e.out, "would stop %s\n", label)
			continue
		}
		// Judged again just before the signal: the pid must still be the same helper.
		now, err := listProcs()
		if err != nil || !stillLeaked(now, p) {
			fmt.Fprintf(e.out, "skip %s: it changed before it could be stopped\n", label)
			continue
		}
		if signalProc(p.pid, 15) != nil || !waitGone(p.pid) {
			fmt.Fprintf(e.out, "skip %s: still running after SIGTERM\n", label)
			continue
		}
		fmt.Fprintf(e.out, "stopped %s\n", label)
	}
}

func stillLeaked(now []psProc, p psProc) bool {
	reap, _ := LeakedHelpers(now, helperMinAge, selfPID())
	for _, r := range reap {
		if r.pid == p.pid && r.cmd == p.cmd {
			return true
		}
	}
	return false
}
