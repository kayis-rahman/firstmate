package claudeaccount

import (
	"fmt"
	"strings"
	"testing"
)

const second = "/home/me/.claude-second"

func fakeLane(path, keychain, state string, session, week int, reset string) string {
	return fmt.Sprintf(`{"provider":"claude","accountLocator":{"path":%q,"keychainService":%q},
"state":{"status":%q,"stale":false},
"windows":[{"id":"seven_day","percentRemaining":%d,"resetsAt":%q}],
"quotaSemantics":{"effectiveAvailability":[
{"scope":"all_models","status":"known","effectivePercentRemaining":%d},
{"scope":"model:fable","status":"known","effectivePercentRemaining":0}]}}`,
		path, keychain, state, week, reset, min(session, week))
}

func TestChoose(t *testing.T) {
	const late, soon = "2026-12-06T06:00:00.4+00:00", "2026-12-04T13:00:00+00:00"
	main := func(session, week int) string {
		return fakeLane("/home/me/.claude", "Claude Code-credentials", "fresh", session, week, late)
	}
	other := func(session, week int, state, reset string) string {
		return fakeLane(second, "Claude Code-credentials-df38aa31", state, session, week, reset)
	}
	for _, tc := range []struct {
		name, model, chosen, err string
		lanes                    []string
	}{
		{name: "soonest reset wins", chosen: second, lanes: []string{main(90, 60), other(50, 40, "fresh", soon)}},
		{name: "tie keeps file order", chosen: "ordinary", lanes: []string{main(90, 60), other(50, 40, "fresh", late)}},
		{name: "weekly limit falls back", chosen: "ordinary", lanes: []string{main(90, 60), other(50, 0, "fresh", soon)}},
		{name: "session limit falls back", chosen: "ordinary", lanes: []string{main(90, 60), other(0, 40, "fresh", soon)}},
		{name: "model window counts", model: "claude-fable-5-2", err: "at its limit", lanes: []string{main(90, 60), other(50, 40, "fresh", soon)}},
		{name: "all at limit", err: "at its limit", lanes: []string{main(0, 60), other(50, 0, "fresh", soon)}},
		{name: "stale refuses", err: "unreadable", lanes: []string{main(90, 60), other(50, 40, "error", soon)}},
		{name: "missing reset refuses", err: "unreadable", lanes: []string{main(90, 60), other(50, 40, "fresh", "")}},
		{name: "missing lane refuses", err: "unreadable", lanes: []string{main(90, 60)}},
		{name: "explicit ~/.claude item is not ordinary", err: "unreadable", lanes: []string{
			fakeLane("/home/me/.claude", "Claude Code-credentials-0000aaaa", "fresh", 9, 9, soon), other(50, 40, "fresh", soon)}},
	} {
		data := `{"providers":[` + strings.Join(tc.lanes, ",") + `]}`
		chosen, report, err := Choose([]byte(data), []string{"ordinary", second}, "/home/me", tc.model)
		if chosen != tc.chosen || (err == nil) != (tc.err == "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: chosen=%q err=%v report=%q", tc.name, chosen, err, report)
		}
		if len(report) != 2 {
			t.Errorf("%s: want evidence for both accounts, got %q", tc.name, report)
		}
	}
	if _, _, err := Choose([]byte("nope"), []string{"ordinary"}, "/home/me", ""); err == nil {
		t.Error("unreadable snapshot did not refuse")
	}
}
