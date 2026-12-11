package ensureagents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, dir string) (int, string, string) {
	t.Helper()
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	var out, errb strings.Builder
	rc := Run([]string{dir}, &out, &errb)
	return rc, out.String(), errb.String()
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCreatesSkeletonAndPointerThenIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	rc, out, _ := run(t, dir)
	if rc != 0 || !strings.HasPrefix(out, "created: AGENTS.md and CLAUDE.md @AGENTS.md pointer in ") {
		t.Fatalf("rc %d out %q", rc, out)
	}
	if got := read(t, filepath.Join(dir, "CLAUDE.md")); got != claudePointer {
		t.Fatalf("pointer %q", got)
	}
	if !strings.Contains(read(t, filepath.Join(dir, "AGENTS.md")), maintHeading) {
		t.Fatal("maintenance section missing")
	}
	if _, out, _ := run(t, dir); !strings.HasPrefix(out, "unchanged: ") {
		t.Fatalf("second run %q", out)
	}
}

func TestPromotesRealClaudeFileAndKeepsCRLF(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# notes\r\nline"), 0o644)
	rc, out, _ := run(t, dir)
	if rc != 0 || !strings.HasPrefix(out, "promoted: ") {
		t.Fatalf("rc %d out %q", rc, out)
	}
	got := read(t, filepath.Join(dir, "AGENTS.md"))
	if !strings.HasPrefix(got, "# notes\r\nline\r\n\r\n## Maintaining this file\r\n") {
		t.Fatalf("agents %q", got)
	}
}

func TestProjectMarkSuppressesSection(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(ProjectMark+"\n# mine\n"), 0o644)
	if rc, out, _ := run(t, dir); rc != 0 || !strings.HasPrefix(out, "wrote: CLAUDE.md") {
		t.Fatalf("rc %d out %q", rc, out)
	}
	if strings.Contains(read(t, filepath.Join(dir, "AGENTS.md")), maintHeading) {
		t.Fatal("section added despite the project mark")
	}
}

func TestConflicts(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("a\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("b\n"), 0o644)
	if rc, _, errb := run(t, dir); rc != 1 || !strings.Contains(errb, "both AGENTS.md and CLAUDE.md are real files") {
		t.Fatalf("rc %d err %q", rc, errb)
	}
	lower := t.TempDir()
	os.WriteFile(filepath.Join(lower, "agents.md"), nil, 0o644)
	if rc, _, errb := run(t, lower); rc != 1 || !strings.Contains(errb, "memory file is named agents.md") {
		t.Fatalf("rc %d err %q", rc, errb)
	}
}
