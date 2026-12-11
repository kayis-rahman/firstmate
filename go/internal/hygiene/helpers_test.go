package hygiene

import (
	"strings"
	"testing"
	"time"
)

func TestIsMCPHelper(t *testing.T) {
	for cmd, want := range map[string]bool{
		"npm exec @coding-solo/godot-mcp":                                                true,
		"/opt/homebrew/bin/npx -y @modelcontextprotocol/server-everything-mcp":           false, // only the godot-mcp leak is matched
		"npm exec @modelcontextprotocol/server-everything-mcp":                           false,
		"npm exec @coding-solo/godot-mcp-extra":                                          false,
		"sh -c some-mcp":                                                                 false,
		"node /Users/k/.npm/_npx/9f2/node_modules/.bin/other-mcp":                        false,
		"sh -c godot-mcp":                                                                true,
		"node /Users/k/.npm/_npx/9f2/node_modules/.bin/godot-mcp":                        true,
		"node /Users/k/.npm/_npx/9f2/node_modules/@coding-solo/godot-mcp/build/index.js": true,
		"npm exec prettier":                                                              false,
		"node /Users/k/app/mcp-notes.js":                                                 false, // not an npm exec server
		"claude --mcp-config npm exec mcp":                                               false,
		"/usr/bin/vim mcp.md":                                                            false,
		"node /Users/k/app/server.js --mcp":                                              false,
	} {
		if got := IsMCPHelper(cmd); got != want {
			t.Errorf("%q: got %v want %v", cmd, got, want)
		}
	}
}

func TestLeakedHelpers(t *testing.T) {
	day := 24 * time.Hour
	p := func(pid, ppid int, age time.Duration, cmd string) psProc {
		return psProc{pid: pid, ppid: ppid, age: age, cmd: cmd}
	}
	const npm, sh, node = "npm exec @coding-solo/godot-mcp", "sh -c godot-mcp", "node /u/.npm/_npx/h/node_modules/.bin/godot-mcp"
	procs := []psProc{
		// an orphaned launcher with its server: both leaked
		p(10, 1, 2*day, npm), p(11, 10, 2*day, sh), p(12, 11, 2*day, node),
		// a launcher under a live claude session: stays
		p(20, 500, 3*day, npm), p(21, 20, 3*day, node), p(500, 1, 3*day, "claude --resume"),
		// a launcher whose parent no longer exists: leaked
		p(30, 999, 40*time.Hour, npm),
		// too young
		p(40, 1, 5*time.Hour, npm),
		// under a live agent through a shell and node wrapper: stays
		p(50, 51, 2*day, npm), p(51, 52, 2*day, "-zsh"), p(52, 1, 2*day, "node /usr/local/bin/codex exec"),
		// started from a shell inside tmux: stays; from a GUI app: stays
		p(60, 61, 2*day, npm), p(61, 62, 2*day, "-zsh"), p(62, 1, 2*day, "tmux: server"),
		p(70, 71, 2*day, npm), p(71, 1, 2*day, "/Applications/Cursor.app/Contents/MacOS/Cursor Helper (Plugin)"),
		// a plain old shell parent that is no agent: leaked
		p(80, 81, 2*day, npm), p(81, 1, 2*day, "-zsh"),
		// a firstmate worker above it: stays
		p(90, 91, 2*day, npm), p(91, 1, 2*day, "bash /h/bin/fm-watch.sh"),
		// an agent whose arguments mention a firstmate path is still named as the agent
		p(97, 98, 2*day, npm), p(98, 1, 2*day, "claude --dangerously-skip-permissions --add-dir /h/firstmate/state/x.inbox"),
		// a godot-mcp node run by hand under a plain shell is not the launcher's child: never listed
		p(93, 94, 2*day, node), p(94, 1, 2*day, "-zsh"),
		// launchd is in the table: an orphaned node child of a dead launcher is leaked
		p(1, 0, 30*day, "/sbin/launchd"), p(88, 1, 2*day, node),
		// another MCP server, however old and orphaned
		p(92, 1, 9*day, "npm exec @modelcontextprotocol/server-everything-mcp"),
		// not a helper, however old and orphaned
		p(95, 1, 9*day, "node /Users/k/app/server.js"), p(96, 1, 9*day, "claude"),
	}
	reap, kept := LeakedHelpers(procs, 24*time.Hour, 99999)
	var got []int
	for _, r := range reap {
		got = append(got, r.pid)
	}
	want := []int{10, 11, 12, 30, 80, 88}
	if len(got) != len(want) {
		t.Fatalf("reap %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("reap %v, want %v", got, want)
		}
	}
	why := map[int]string{}
	for _, k := range kept {
		why[k.proc.pid] = k.why
	}
	for pid, sub := range map[int]string{20: "claude pid 500", 21: "claude pid 500", 50: "codex pid 52", 60: "tmux pid 62", 70: "an app pid 71", 90: "a firstmate process pid 91", 97: "claude pid 98"} {
		if !strings.Contains(why[pid], sub) {
			t.Errorf("pid %d: kept because %q, want %q", pid, why[pid], sub)
		}
	}
	if _, ok := why[40]; ok {
		t.Error("a young helper was even reported")
	}
	// the sweep never reaps itself
	if r, _ := LeakedHelpers([]psProc{p(10, 1, 2*day, npm)}, day, 10); len(r) != 0 {
		t.Error("reaped itself")
	}
}

func helperTable() string {
	return "  10     1 2-03:04:05  0:10.00 npm exec @coding-solo/godot-mcp\n" +
		"  12    10 2-03:04:05  0:05.00 node /u/.npm/_npx/h/node_modules/.bin/godot-mcp\n" +
		"  20   500 3-00:00:00  0:10.00 npm exec @coding-solo/godot-mcp\n" +
		" 500     1 3-00:00:00  9:00.00 claude --resume\n"
}

func TestSweepLeakedHelpers(t *testing.T) {
	fakeTools(t, helperTable(), "", "", "")
	e, out := testEnv(t, false)
	sent := quick(t, func(int) bool { return true })
	e.sweepLeakedHelpers()
	s := out.String()
	for _, want := range []string{"would stop leaked helper pid=10 age=51h4m0s", "would stop leaked helper pid=12", "skip helper pid=20 age=72h0m0s: its parent session is alive (claude pid 500)"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if len(*sent) != 0 {
		t.Fatalf("a dry run signalled %v", *sent)
	}
	out.Reset()
	e.yes = true
	e.sweepLeakedHelpers()
	if len(*sent) != 2 || (*sent)[0] != [2]int{10, 15} || (*sent)[1] != [2]int{12, 15} {
		t.Fatalf("signals %v, want SIGTERM to 10 and 12 only", *sent)
	}
	if !strings.Contains(out.String(), "stopped leaked helper pid=10") {
		t.Errorf("no outcome line:\n%s", out)
	}
}

func TestSweepLeakedHelpersReportsAStubbornOne(t *testing.T) {
	fakeTools(t, helperTable(), "", "", "")
	e, out := testEnv(t, true)
	quick(t, func(int) bool { return false })
	e.sweepLeakedHelpers()
	if !strings.Contains(out.String(), "skip leaked helper pid=10") || !strings.Contains(out.String(), "still running after SIGTERM") {
		t.Fatalf("no reason for a helper that would not stop:\n%s", out)
	}
}
