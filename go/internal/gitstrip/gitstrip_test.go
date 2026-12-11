package gitstrip

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsAIAttributionLine(t *testing.T) {
	t.Setenv("LC_ALL", "C")
	cases := map[string]bool{
		"Co-authored-by: Claude <noreply@anthropic.com>":                      true,
		"CO-AUTHORED-BY: cursor agent <CursorAgent@cursor.com>":               true,
		"  Co-Authored-By: Codex  \r":                                         true,
		"Co-authored-by: Bot <noreply@commandcode.ai>":                        true,
		"Generated with [Cortex Code](https://docs.snowflake.com/en/x)":       true,
		"Generated with [Cortex Code](https://docs.snowflake.com/en/x) extra": false,
		"Generated with my own hands":                                         false,
		"Co-authored-by: Jane Doe <jane@example.com>":                         false,
		"Co-authored-by: Jane Doe <jane@anthropic.com>":                       false,
		"Co-authored-by: Someone <cursoragent>":                               false,
		"Co-authored-by:":                                                     false,
		"XCo-authored-by: Claude":                                             false,
		"":                                                                    false,
	}
	for line, want := range cases {
		if got := IsAIAttributionLine(line); got != want {
			t.Errorf("IsAIAttributionLine(%q) = %v, want %v", line, got, want)
		}
	}
}

func TestStripMessageKeepsHumansAndTerminatesLines(t *testing.T) {
	t.Setenv("LC_ALL", "C")
	in := "fix: x\n\nCo-authored-by: Claude <noreply@anthropic.com>\nCo-authored-by: Jane <j@e.com>\nlast"
	want := "fix: x\n\nCo-authored-by: Jane <j@e.com>\nlast\n"
	if got := string(StripMessage([]byte(in))); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got := StripMessage(nil); len(got) != 0 {
		t.Fatalf("empty message grew to %q", got)
	}
	if got := string(StripMessage([]byte("a\x00b\nCo-authored-by: Cla\x00ude\n"))); got != "a\nCo-authored-by: Cla\n" {
		t.Fatalf("NUL handling: %q", got)
	}
}

func TestNoBreakSpaceIsSpaceOnlyInUTF8Locale(t *testing.T) {
	line := "\u00a0Co-authored-by: Claude"
	t.Setenv("LC_ALL", "en_IE.UTF-8")
	if !IsAIAttributionLine(line) {
		t.Error("UTF-8 locale: no-break space before the trailer should be trimmed")
	}
	t.Setenv("LC_ALL", "C")
	if IsAIAttributionLine(line) {
		t.Error("C locale: no-break space is not white space")
	}
}

func scratchRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v %s", err, out)
	}
	return dir
}

func TestInstallWritesHooksNamingTheShellEntryPoint(t *testing.T) {
	repo := scratchRepo(t)
	hooks := filepath.Join(t.TempDir(), "h'ooks")
	self := "/code/bin/fm-git-strip-ai-trailers.sh"
	var stderr bytes.Buffer
	if rc := Run([]string{"install", hooks, repo}, self, &stderr); rc != 0 {
		t.Fatalf("install rc=%d stderr=%s", rc, stderr.String())
	}
	t.Cleanup(func() { os.Chmod(hooks, 0o700) })
	st, err := os.Stat(hooks)
	if err != nil || st.Mode().Perm() != 0o500 {
		t.Fatalf("hooks dir mode: %v %v", st, err)
	}
	commitMsg, err := os.ReadFile(filepath.Join(hooks, "commit-msg"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(commitMsg), "'"+self+"' \"$1\" || exit $?\n") {
		t.Errorf("commit-msg does not call the shell entry point:\n%s", commitMsg)
	}
	if !strings.Contains(string(commitMsg), "ours='"+physical(t, hooks)+"'") {
		t.Errorf("commit-msg does not record its own directory:\n%s", commitMsg)
	}
	entries, _ := os.ReadDir(hooks)
	if len(entries) != len(ClientHooks)+1 {
		t.Errorf("got %d hooks, want %d", len(entries), len(ClientHooks)+1)
	}
	for _, e := range entries {
		info, _ := e.Info()
		if info.Mode().Perm() != 0o500 {
			t.Errorf("%s mode %v", e.Name(), info.Mode().Perm())
		}
	}
	for _, name := range []string{"reference-transaction", "post-index-change"} {
		if _, err := os.Stat(filepath.Join(hooks, name)); err == nil {
			t.Errorf("%s must stay excluded", name)
		}
	}
}

func physical(t *testing.T, p string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(real, "'", "'\\''")
}

func TestInstallPushGuardAndNoStrip(t *testing.T) {
	repo := scratchRepo(t)
	guard := filepath.Join(t.TempDir(), "g")
	os.WriteFile(guard, []byte("rules\n"), 0o600)
	hooks := filepath.Join(t.TempDir(), "h")
	var stderr bytes.Buffer
	if rc := Run([]string{"install", "--no-strip", "--push-guard", guard, hooks, repo}, "/code/bin/fm-git-strip-ai-trailers.sh", &stderr); rc != 0 {
		t.Fatalf("rc=%d %s", rc, stderr.String())
	}
	t.Cleanup(func() { os.Chmod(hooks, 0o700) })
	cm, _ := os.ReadFile(filepath.Join(hooks, "commit-msg"))
	if strings.Contains(string(cm), "fm-git-strip-ai-trailers.sh") {
		t.Errorf("--no-strip commit-msg still strips:\n%s", cm)
	}
	pp, _ := os.ReadFile(filepath.Join(hooks, "pre-push"))
	if !strings.Contains(string(pp), "'/code/bin/fm-git-push-guard.sh' '") {
		t.Errorf("pre-push does not run the guard:\n%s", pp)
	}
	if st, err := os.Stat(filepath.Join(hooks, "fm-push-guard")); err != nil || st.Mode().Perm() != 0o400 {
		t.Errorf("guard copy: %v %v", st, err)
	}
}

func TestEnvFileAppendsAfterInheritedEntries(t *testing.T) {
	hooks := t.TempDir()
	out := filepath.Join(t.TempDir(), "env")
	var stderr bytes.Buffer
	if err := WriteEnvFile(hooks, out, "007", &stderr); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	want := "export GIT_CONFIG_KEY_7=core.hooksPath GIT_CONFIG_VALUE_7='" + physical(t, hooks) + "' GIT_CONFIG_COUNT=8\n"
	if string(got) != want {
		t.Fatalf("got %q want %q", got, want)
	}
	for _, bad := range []string{"abc", "2147483647", "99999999999"} {
		if err := WriteEnvFile(hooks, out, bad, &stderr); err == nil {
			t.Errorf("count %q should be refused", bad)
		}
	}
}

func TestRunUsageExitCodes(t *testing.T) {
	for _, args := range [][]string{nil, {"--help"}, {"-x", "f"}, {"install"}, {"install", "--bogus", "a", "b"}, {"env-file", "a"}} {
		var stderr bytes.Buffer
		if rc := Run(args, "self", &stderr); rc != 2 || !strings.HasPrefix(stderr.String(), "usage:\n") {
			t.Errorf("Run(%v) rc=%d stderr=%q", args, rc, stderr.String())
		}
	}
	var stderr bytes.Buffer
	if rc := Run([]string{filepath.Join(t.TempDir(), "missing")}, "self", &stderr); rc != 1 || !strings.Contains(stderr.String(), "error: commit message file not found: ") {
		t.Errorf("missing file rc=%d stderr=%q", rc, stderr.String())
	}
}
