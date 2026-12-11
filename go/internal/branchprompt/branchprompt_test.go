package branchprompt

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, _ := os.Getwd()
	return filepath.Clean(filepath.Join(wd, "..", "..", ".."))
}

// TestMatchesShellGenerator runs both generators on the same tree and demands
// identical bytes, which is the prefix-stability contract.
func TestMatchesShellGenerator(t *testing.T) {
	root := repoRoot(t)
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	home := t.TempDir()
	env := Env{Home: home}
	for _, include := range []string{"", "Be kind.\n\n", "  \n"} {
		os.MkdirAll(filepath.Join(home, "config"), 0o755)
		inc := filepath.Join(home, "config", "branch-prompt-include.md")
		os.Remove(inc)
		if include != "" {
			os.WriteFile(inc, []byte(include), 0o644)
		}
		cmd := exec.Command("bash", filepath.Join(root, "bin", "fm-branch-prompt.sh"))
		cmd.Env = append(os.Environ(), "FM_HOME="+home, "FM_CONFIG_OVERRIDE=", "FM_ROOT_OVERRIDE=")
		want, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		var got, errb strings.Builder
		if rc := Run(root, env, &got, &errb); rc != 0 {
			t.Fatalf("rc %d: %s", rc, errb.String())
		}
		if got.String() != string(want) {
			t.Fatalf("include %q: go output differs from shell (%d vs %d bytes)", include, got.Len(), len(want))
		}
	}
}

func TestIncludeLocationPrecedence(t *testing.T) {
	cases := []struct {
		env  Env
		want string
	}{
		{Env{ConfigOverride: "/c", Home: "/h", RootOverride: "/r"}, "/c/branch-prompt-include.md"},
		{Env{Home: "/h", RootOverride: "/r"}, "/h/config/branch-prompt-include.md"},
		{Env{RootOverride: "/r"}, "/r/config/branch-prompt-include.md"},
		{Env{}, "/t/config/branch-prompt-include.md"},
	}
	for _, c := range cases {
		if got := c.env.IncludeFile("/t"); got != c.want {
			t.Errorf("%+v -> %s, want %s", c.env, got, c.want)
		}
	}
}

func TestUnusableIncludeStopsBeforeOutput(t *testing.T) {
	root := repoRoot(t)
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "config", "branch-prompt-include.md"), 0o755)
	var out, errb strings.Builder
	if rc := Run(root, Env{Home: home}, &out, &errb); rc != 1 || out.Len() != 0 || !strings.Contains(errb.String(), "must be a readable regular file") {
		t.Fatalf("rc %d out %d err %q", rc, out.Len(), errb.String())
	}
}
