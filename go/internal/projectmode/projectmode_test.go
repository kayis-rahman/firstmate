package projectmode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	reg := filepath.Join(t.TempDir(), "projects.md")
	rows := "- app [local-only +yolo] - a\n- app two [pr=manual no-mistakes-prod-only branch=] - b\n" +
		"- ger [forge=gerrit direct-PR +yolo] - c\n- bad [direct-PR forge=gitlab] - d\n- old - e\n"
	if err := os.WriteFile(reg, []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args string
		code int
		out  string
	}{
		{"app", 0, "local-only on\n"},
		{"app two", 0, "no-mistakes off\n"},
		{"--raw|app two", 0, "no-mistakes-prod-only off\n"},
		{"--branch-prefix|app two", 0, "\n"},
		{"--pr|app two", 0, "manual\n"},
		{"ger", 0, "direct-PR off\n"},
		{"--forge|ger", 0, "gerrit\n"},
		{"bad", 3, ""},
		{"--branch-prefix|bad", 0, "fm/\n"},
		{"old", 0, "no-mistakes off\n"},
		{"ap", 0, "no-mistakes off\n"},
		{"--forge|ap", 0, "none\n"},
		{"", 1, ""},
	} {
		args := strings.Split(c.args, "|")
		if c.args == "app two" {
			args = []string{c.args}
		}
		var out, errOut strings.Builder
		if code := Run(args, reg, &out, &errOut); code != c.code || out.String() != c.out {
			t.Errorf("%q: got %d %q (%s), want %d %q", c.args, code, out.String(), errOut.String(), c.code, c.out)
		}
	}
}

func TestDistance(t *testing.T) {
	for key, want := range map[string]int{"forge": 0, "forg": 1, "Forge": 1, "frge": 1, "branch": 6} {
		if got := distance(key, "forge"); got != want {
			t.Errorf("distance(%q) = %d, want %d", key, got, want)
		}
	}
}
