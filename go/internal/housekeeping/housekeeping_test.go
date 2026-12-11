package housekeeping

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCksumMatchesCksumTool(t *testing.T) {
	if _, err := exec.LookPath("cksum"); err != nil {
		t.Skip("cksum not installed")
	}
	for _, in := range []string{"", "hello", "a:b:c", strings.Repeat("x", 300), "/tmp/path:cache:inactive-recognized-cache-review-required"} {
		cmd := exec.Command("cksum")
		cmd.Stdin = strings.NewReader(in)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := itemID(in); got != strings.Fields(string(out))[0] {
			t.Errorf("cksum(%q) = %s, tool says %s", in, got, out)
		}
	}
}

func TestGlobSkipsHiddenAndSorts(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"b.meta", "a.meta", ".h.meta", "Z.meta", "c.status"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	got := glob(dir + "/*.meta")
	want := []string{dir + "/Z.meta", dir + "/a.meta", dir + "/b.meta"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v want %v", got, want)
	}
	if !wildMatch("*lavish*", "x-lavish-y") || wildMatch("a*a", "a") || !wildMatch("*build*", "my-build") {
		t.Fatal("wildMatch")
	}
}

func TestIfsTabCollapsesLikeBashRead(t *testing.T) {
	got := ifsTab("\t\tkeep\t\t12\tp q\tact\td e\t\t", 5)
	want := []string{"keep", "12", "p q", "act", "d e"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
	if f := ifsTab("a\tb", 5); f[0] != "a" || f[1] != "b" || f[2] != "" {
		t.Fatalf("short line %q", f)
	}
}

func TestScanAndDryRunApply(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", filepath.Join(home, "tmp"))
	t.Setenv("PATH", "/usr/bin:/bin")
	os.MkdirAll(filepath.Join(home, "no-mistakes", "logs"), 0o755)
	log := filepath.Join(home, "no-mistakes", "logs", "old.log")
	os.WriteFile(log, []byte("x"), 0o644)
	old := os.Chtimes(log, timeAgo(10), timeAgo(10))
	if old != nil {
		t.Fatal(old)
	}
	var out, errb strings.Builder
	c := &Config{ScriptDir: home + "/bin", Root: home, HomeDir: home, State: home + "/state", Home: home, Stdout: &out, Stderr: &errb}
	report := filepath.Join(home, "report.tsv")
	if rc := c.scan(report); rc != 0 {
		t.Fatalf("scan rc %d: %s", rc, errb.String())
	}
	b, _ := os.ReadFile(report)
	var id string
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Split(l, "\t"); len(f) == 5 && f[0] == "safe" && f[3] == "log" {
			id = f[1]
		}
	}
	if id == "" {
		t.Fatalf("no old log row in %q", b)
	}
	approved := filepath.Join(home, "approved.txt")
	os.WriteFile(approved, []byte(id+"\n"), 0o644)
	out.Reset()
	if rc := c.apply(report, approved, ""); rc != 0 || !strings.HasPrefix(out.String(), "DRY-RUN\t"+id+"\t") {
		t.Fatalf("dry run rc %d out %q err %q", rc, out.String(), errb.String())
	}
	if _, err := os.Stat(log); err != nil {
		t.Fatal("dry run removed the log")
	}
	if rc := c.apply(report, approved, "--execute"); rc != 0 {
		t.Fatalf("execute rc %d: %s", rc, errb.String())
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("approved log still present")
	}
	if rb, _ := os.ReadFile(c.State + "/housekeeping-receipts.tsv"); !strings.HasPrefix(string(rb), "RECEIPT\t"+id+"\tlog\t") {
		t.Fatalf("receipt %q", rb)
	}
	os.WriteFile(approved, []byte("999\n"), 0o644)
	errb.Reset()
	if rc := c.apply(report, approved, ""); rc != 1 || !strings.Contains(errb.String(), "unapproved item: 999") {
		t.Fatalf("rc %d err %q", rc, errb.String())
	}
}

func timeAgo(days int) time.Time { return time.Now().Add(-time.Duration(days) * 24 * time.Hour) }
