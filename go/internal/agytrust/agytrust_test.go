package agytrust

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

type fixture struct {
	base, home, proj, wt string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{base: base, home: base + "/home", proj: base + "/proj", wt: base + "/wt"}
	for _, d := range []string{f.home, f.proj} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	git(t, f.proj, "init", "-q")
	git(t, f.proj, "commit", "-q", "--allow-empty", "-m", "init")
	git(t, f.proj, "worktree", "add", "-q", f.wt, "-b", "task")
	return f
}

func (f fixture) store() string { return f.home + "/.gemini/antigravity-cli/settings.json" }

func (f fixture) writeStore(t *testing.T, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.store()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.store(), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) readStore() string {
	b, err := os.ReadFile(f.store())
	if err != nil {
		return ""
	}
	return string(b)
}

func run(home string, args ...string) (int, string, string) {
	var out, errOut strings.Builder
	code := Run(args, home, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestTrustsLogicalAndResolvedWorktreeAndKeepsStore(t *testing.T) {
	f := newFixture(t)
	link := f.base + "/wt-link"
	if err := os.Symlink(f.wt, link); err != nil {
		t.Fatal(err)
	}
	f.writeStore(t, `{"model":"m","allowNonWorkspaceAccess":true,"trustedWorkspaces":["/elsewhere"]}`)
	code, out, errOut := run(f.home, link, f.proj)
	if code != 0 || errOut != "" || out != fmt.Sprintf("trusted: %s (%s)\n", link, f.wt) {
		t.Fatalf("got %d %q %q", code, out, errOut)
	}
	want := fmt.Sprintf("{\n  \"model\": \"m\",\n  \"allowNonWorkspaceAccess\": true,\n  \"trustedWorkspaces\": [\n    \"/elsewhere\",\n    %q,\n    %q\n  ]\n}\n", link, f.wt)
	if got := f.readStore(); got != want {
		t.Fatalf("store:\n%s\nwant:\n%s", got, want)
	}
	if fi, _ := os.Stat(f.store()); fi.Mode().Perm() != 0o600 {
		t.Fatalf("store mode %v", fi.Mode().Perm())
	}
	if code, _, _ := run(f.home, link, f.proj); code != 0 || f.readStore() != want {
		t.Fatalf("repeat registration changed the store")
	}
}

func TestCreatesMissingStore(t *testing.T) {
	f := newFixture(t)
	code, out, _ := run(f.home, f.wt, f.proj)
	if code != 0 || out != "trusted: "+f.wt+"\n" {
		t.Fatalf("got %d %q", code, out)
	}
	if got, want := f.readStore(), fmt.Sprintf("{\n  \"trustedWorkspaces\": [\n    %q\n  ]\n}\n", f.wt); got != want {
		t.Fatalf("store %q want %q", got, want)
	}
}

func TestRefusesOutOfScopePaths(t *testing.T) {
	f := newFixture(t)
	other := f.base + "/other"
	os.MkdirAll(other, 0o755)
	git(t, other, "init", "-q")
	git(t, other, "commit", "-q", "--allow-empty", "-m", "init")
	git(t, other, "worktree", "add", "-q", f.base+"/owt", "-b", "ob")
	plain := f.base + "/plain"
	os.MkdirAll(plain, 0o755)
	os.MkdirAll(f.wt+"/sub", 0o755)
	f.writeStore(t, `{"trustedWorkspaces":[]}`)
	cases := []struct {
		name string
		args []string
		home string
		want string
	}{
		{"primary checkout", []string{f.proj, f.proj}, f.home, "is a primary checkout, not an isolated worktree"},
		{"home directory", []string{f.home, f.proj}, f.home, "is the home directory, not a worktree"},
		{"filesystem root", []string{"/", f.proj}, f.home, "'/' is the filesystem root, not a worktree"},
		{"plain directory", []string{plain, f.proj}, f.home, "is not inside a git repository"},
		{"subdirectory of a worktree", []string{f.wt + "/sub", f.proj}, f.home, "is not a worktree root"},
		{"git directory", []string{f.proj + "/.git", f.proj}, f.home, "is not inside a git repository"},
		{"worktree git file", []string{f.wt + "/.git", f.proj}, f.home, "is not an accessible directory"},
		{"worktree of another repository", []string{f.base + "/owt", f.proj}, f.home, "is not a worktree of project"},
		{"missing worktree", []string{f.base + "/nope", f.proj}, f.home, "worktree '" + f.base + "/nope' is not an accessible directory"},
		{"missing project", []string{f.wt, f.base + "/nope"}, f.home, "project '" + f.base + "/nope' is not an accessible directory"},
		{"plain project", []string{f.wt, plain}, f.home, "is not inside a git repository"},
		{"no home", []string{f.wt, f.proj}, "", "HOME is not set"},
		{"missing home", []string{f.wt, f.proj}, f.base + "/nohome", "HOME '" + f.base + "/nohome' is not an accessible directory"},
		{"home is the worktree", []string{f.wt, f.proj}, f.wt, "is the home directory, not a worktree"},
	}
	for _, c := range cases {
		code, out, errOut := run(c.home, c.args...)
		if code != 1 || out != "" || !strings.Contains(errOut, "error: refusing to pre-register agy trust: ") || !strings.Contains(errOut, c.want) {
			t.Errorf("%s: got %d %q %q, want refusal containing %q", c.name, code, out, errOut, c.want)
		}
	}
	if got := f.readStore(); got != `{"trustedWorkspaces":[]}` {
		t.Errorf("a refusal rewrote the store: %q", got)
	}
}

func TestRelativeAndTraversalSpellings(t *testing.T) {
	f := newFixture(t)
	os.MkdirAll(f.base+"/plain", 0o755)
	t.Chdir(f.base + "/plain")
	code, out, errOut := run(f.home, "../wt/../wt", "../proj")
	if code != 0 || out != "trusted: "+f.wt+"\n" {
		t.Fatalf("got %d %q %q", code, out, errOut)
	}
	if code, _, _ := run(f.home, "..", f.proj); code != 1 {
		t.Fatalf("the parent of a worktree must be refused")
	}
}

func TestDoubleLeadingSlashIsRefusedLikeBash(t *testing.T) {
	f := newFixture(t)
	code, out, errOut := run(f.home, "/"+f.wt, f.proj)
	if code != 1 || out != "" || !strings.Contains(errOut, "is not a worktree root") {
		t.Fatalf("got %d %q %q", code, out, errOut)
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"-h"}, {"--help"}, {""}, {"a"}, {"a", "b", "c"}, {"--secondmate-home"}, {"--secondmate-home", "a"}, {"--secondmate-home", "a", "b", "c"}} {
		code, out, errOut := run("/", args...)
		if code != 2 || out != "" || errOut != usageText {
			t.Errorf("%v: got %d %q %q", args, code, out, errOut)
		}
	}
}

func TestUnusableStoreIsRefusedAndLeftAlone(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct{ content, want string }{
		{"{not json", "could not record trust"},
		{"[]", "is not a JSON object"},
		{"null", "is not a JSON object"},
		{"5", "is not a JSON object"},
		{`{"trustedWorkspaces":"x"}`, "non-array \"trustedWorkspaces\" value"},
		{`{"trustedWorkspaces":{}}`, "non-array \"trustedWorkspaces\" value"},
	} {
		f.writeStore(t, c.content)
		code, out, errOut := run(f.home, f.wt, f.proj)
		if code != 1 || out != "" || !strings.Contains(errOut, c.want) || f.readStore() != c.content {
			t.Errorf("%q: got %d %q %q store %q", c.content, code, out, errOut, f.readStore())
		}
	}
	for _, empty := range []string{"", " \n\t"} {
		f.writeStore(t, empty)
		if code, _, errOut := run(f.home, f.wt, f.proj); code != 0 {
			t.Errorf("%q: empty store must be treated as {}: %d %q", empty, code, errOut)
		}
	}
	f.writeStore(t, `{"trustedWorkspaces":null,"z":2}`)
	if code, _, _ := run(f.home, f.wt, f.proj); code != 0 || !strings.Contains(f.readStore(), `"z": 2`) {
		t.Errorf("a null trustedWorkspaces must become a list: %q", f.readStore())
	}
}

func TestStoreFileKindsAreRefused(t *testing.T) {
	f := newFixture(t)
	os.MkdirAll(f.store(), 0o755)
	if code, _, errOut := run(f.home, f.wt, f.proj); code != 1 || !strings.Contains(errOut, "is not a regular file") {
		t.Errorf("directory store: %d %q", code, errOut)
	}
	os.Remove(f.store())
	os.Symlink(f.base+"/nowhere.json", f.store())
	if code, _, errOut := run(f.home, f.wt, f.proj); code != 1 || !strings.Contains(errOut, "is a symlink whose target cannot be resolved") {
		t.Errorf("dangling store symlink: %d %q", code, errOut)
	}
	os.Remove(f.store())
	real := f.base + "/real.json"
	os.WriteFile(real, []byte("{}"), 0o644)
	os.Symlink(real, f.store())
	if code, _, errOut := run(f.home, f.wt, f.proj); code != 0 {
		t.Errorf("store symlink: %d %q", code, errOut)
	}
	if b, _ := os.ReadFile(real); !strings.Contains(string(b), f.wt) {
		t.Errorf("a symlinked store must be updated through the link: %q", b)
	}
	if fi, _ := os.Lstat(f.store()); fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the store symlink was replaced")
	}
	os.Chmod(real, 0o400)
	if code, _, errOut := run(f.home, f.wt, f.proj); os.Geteuid() != 0 && (code != 1 || !strings.Contains(errOut, "is not writable")) {
		t.Errorf("read-only store: %d %q", code, errOut)
	}
}

func TestStoreMovedWhileRecording(t *testing.T) {
	f := newFixture(t)
	f.writeStore(t, "{}")
	t.Cleanup(func() { beforeRename, afterRename = func() {}, func() {} })

	calls := 0
	beforeRename = func() {
		calls++
		if calls == 1 {
			f.writeStore(t, `{"other":1}`)
		}
	}
	if code, _, errOut := run(f.home, f.wt, f.proj); code != 0 || !strings.Contains(f.readStore(), `"other": 1`) || !strings.Contains(f.readStore(), f.wt) {
		t.Fatalf("one move must be retried and merged: %d %q %q", code, errOut, f.readStore())
	}

	f.writeStore(t, "{}")
	n := 0
	beforeRename = func() { n++; f.writeStore(t, fmt.Sprintf(`{"n":%d}`, n)) }
	code, _, errOut := run(f.home, f.wt, f.proj)
	if code != 1 || !strings.Contains(errOut, "was modified while trust was being recorded; refusing to overwrite it") || strings.Contains(f.readStore(), f.wt) {
		t.Fatalf("a store that keeps moving must be refused untouched: %d %q %q", code, errOut, f.readStore())
	}
	entries, _ := os.ReadDir(filepath.Dir(f.store()))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".settings.json.fm-trust.") {
			t.Errorf("left a temp file behind: %s", e.Name())
		}
	}
}

func TestTrustDroppedAfterRenameIsRefused(t *testing.T) {
	f := newFixture(t)
	f.writeStore(t, "{}")
	t.Cleanup(func() { afterRename = func() {} })
	afterRename = func() { os.WriteFile(f.store(), []byte("{}"), 0o600) }
	code, _, errOut := run(f.home, f.wt, f.proj)
	if code != 1 || !strings.Contains(errOut, "did not retain trust for "+f.wt+" after 3 attempts") {
		t.Fatalf("got %d %q", code, errOut)
	}
}

func TestGitEnvironmentDoesNotRedirectTheScopeTest(t *testing.T) {
	f := newFixture(t)
	t.Setenv("GIT_DIR", f.base+"/nonexistent")
	t.Setenv("GIT_WORK_TREE", f.base)
	if code, _, errOut := run(f.home, f.wt, f.proj); code != 0 {
		t.Fatalf("got %d %q", code, errOut)
	}
}

func seedSecondmate(base, id string) string {
	dir := base + "/sm"
	for _, d := range []string{"bin", "data", "state", "config", "projects"} {
		os.MkdirAll(dir+"/"+d, 0o755)
	}
	os.WriteFile(dir+"/AGENTS.md", nil, 0o644)
	os.WriteFile(dir+"/.fm-secondmate-home", []byte(id+"\n"), 0o644)
	return dir
}

func TestSecondmateHome(t *testing.T) {
	f := newFixture(t)
	sm := seedSecondmate(f.base, "sm1")
	if code, out, errOut := run(f.home, "--secondmate-home", sm, "sm1"); code != 0 || out != "trusted: "+sm+"\n" {
		t.Fatalf("got %d %q %q", code, out, errOut)
	}
	for _, c := range []struct{ id, want string }{
		{"other", "is marked for secondmate 'sm1', not 'other'"},
		{"", "no secondmate id was supplied"},
	} {
		if code, _, errOut := run(f.home, "--secondmate-home", sm, c.id); code != 1 || !strings.Contains(errOut, c.want) {
			t.Errorf("%q: %d %q", c.id, code, errOut)
		}
	}
	outside := f.base + "/outside"
	os.MkdirAll(outside, 0o755)
	os.Remove(sm + "/data")
	os.Symlink(outside, sm+"/data")
	if code, _, errOut := run(f.home, "--secondmate-home", sm, "sm1"); code != 1 || !strings.Contains(errOut, "resolves to '"+outside+"', outside the home") {
		t.Errorf("escaping data link: %d %q", code, errOut)
	}
	os.Remove(sm + "/data")
	os.Symlink("nowhere", sm+"/data")
	if code, _, errOut := run(f.home, "--secondmate-home", sm, "sm1"); code != 1 || !strings.Contains(errOut, "is a broken symlink") {
		t.Errorf("broken data link: %d %q", code, errOut)
	}
	os.Remove(sm + "/data")
	os.MkdirAll(sm+"/data", 0o755)
	os.Remove(sm + "/.fm-secondmate-home")
	os.WriteFile(f.base+"/marker", []byte("sm1"), 0o644)
	os.Symlink(f.base+"/marker", sm+"/.fm-secondmate-home")
	if code, _, errOut := run(f.home, "--secondmate-home", sm, "sm1"); code != 1 || !strings.Contains(errOut, "is a symlink; a seeded secondmate home carries the marker as a regular file") {
		t.Errorf("symlinked marker: %d %q", code, errOut)
	}
}

// goldens are Node's JSON.stringify(JSON.parse(input), null, 2), the engine the
// shell script used to rewrite the store.
var goldens = []struct{ in, want string }{
	{"{}", "{}"},
	{"[]", "[]"},
	{"{\"a\":1}", "{\n  \"a\": 1\n}"},
	{"{\"trustedWorkspaces\":[\"/x\"],\"model\":\"m\"}", "{\n  \"trustedWorkspaces\": [\n    \"/x\"\n  ],\n  \"model\": \"m\"\n}"},
	{"{\"a\":1.0,\"b\":1e3,\"c\":1E+3,\"d\":-0,\"e\":0.1,\"f\":123456789012345678901,\"g\":1e21,\"h\":1e-7,\"i\":0.000001,\"j\":1.5e300,\"k\":-1.25e-10,\"l\":5e-324,\"m\":1e999,\"n\":100,\"o\":4.0e0,\"p\":12345678901234567890123,\"q\":0.30000000000000004,\"r\":1e22,\"s\":123e-20,\"t\":-1e-7,\"u\":2.5E10,\"v\":1.7976931348623157e308,\"w\":9007199254740993,\"x\":0.1e1,\"y\":-1e21,\"z\":1e-6}", "{\n  \"a\": 1,\n  \"b\": 1000,\n  \"c\": 1000,\n  \"d\": 0,\n  \"e\": 0.1,\n  \"f\": 123456789012345680000,\n  \"g\": 1e+21,\n  \"h\": 1e-7,\n  \"i\": 0.000001,\n  \"j\": 1.5e+300,\n  \"k\": -1.25e-10,\n  \"l\": 5e-324,\n  \"m\": null,\n  \"n\": 100,\n  \"o\": 4,\n  \"p\": 1.2345678901234568e+22,\n  \"q\": 0.30000000000000004,\n  \"r\": 1e+22,\n  \"s\": 1.23e-18,\n  \"t\": -1e-7,\n  \"u\": 25000000000,\n  \"v\": 1.7976931348623157e+308,\n  \"w\": 9007199254740992,\n  \"x\": 1,\n  \"y\": -1e+21,\n  \"z\": 0.000001\n}"},
	{"{\"a\":\"\\u00e9\\u2028\\ud83d\\ude00\",\"b\":\"\\ud800\",\"c\":\"\\udc00x\",\"d\":\"a\\/b\",\"e\":\"\\b\\f\\n\\r\\t\\\"\\\\\",\"f\":\"\\u0001\\u001f\\u007f\",\"g\":\"\u00e9\u20ac\U0001f600\",\"h\":\"<>&\",\"i\":\"\\ud83d\",\"j\":\"\\ud83d\\u0041\",\"k\":\"\\udbff\\udfff\",\"l\":\"\\uD83D\\uDE00\",\"m\":\"\\u00E9\",\"n\":\"\\u0000\"}", "{\n  \"a\": \"\u00e9\u2028\U0001f600\",\n  \"b\": \"\\ud800\",\n  \"c\": \"\\udc00x\",\n  \"d\": \"a/b\",\n  \"e\": \"\\b\\f\\n\\r\\t\\\"\\\\\",\n  \"f\": \"\\u0001\\u001f\x7f\",\n  \"g\": \"\u00e9\u20ac\U0001f600\",\n  \"h\": \"<>&\",\n  \"i\": \"\\ud83d\",\n  \"j\": \"\\ud83dA\",\n  \"k\": \"\U0010ffff\",\n  \"l\": \"\U0001f600\",\n  \"m\": \"\u00e9\",\n  \"n\": \"\\u0000\"\n}"},
	{"{\"b\":1,\"2\":2,\"a\":3,\"10\":4,\"1\":5,\"4294967294\":6,\"4294967295\":7,\"01\":8,\"-1\":9,\"1.5\":10,\"\":11,\"__proto__\":12,\"constructor\":13,\"0\":14}", "{\n  \"0\": 14,\n  \"1\": 5,\n  \"2\": 2,\n  \"10\": 4,\n  \"4294967294\": 6,\n  \"b\": 1,\n  \"a\": 3,\n  \"4294967295\": 7,\n  \"01\": 8,\n  \"-1\": 9,\n  \"1.5\": 10,\n  \"\": 11,\n  \"__proto__\": 12,\n  \"constructor\": 13\n}"},
	{"{\"a\":1,\"b\":2,\"a\":3,\"trustedWorkspaces\":[\"x\"],\"trustedWorkspaces\":[\"y\"]}", "{\n  \"a\": 3,\n  \"b\": 2,\n  \"trustedWorkspaces\": [\n    \"y\"\n  ]\n}"},
	{"{\"a\":{\"b\":[1,[2,[]],{}],\"c\":{\"d\":null,\"e\":[{\"f\":true,\"g\":false}]}},\"h\":[],\"i\":{}}", "{\n  \"a\": {\n    \"b\": [\n      1,\n      [\n        2,\n        []\n      ],\n      {}\n    ],\n    \"c\": {\n      \"d\": null,\n      \"e\": [\n        {\n          \"f\": true,\n          \"g\": false\n        }\n      ]\n    }\n  },\n  \"h\": [],\n  \"i\": {}\n}"},
	{" \n\t{ \"trustedWorkspaces\" : [ ] } \r\n", "{\n  \"trustedWorkspaces\": []\n}"},
	{"{\"\u00e9\":\"x\",\"\U0001f600\":1,\"\\ud800\":2}", "{\n  \"\u00e9\": \"x\",\n  \"\U0001f600\": 1,\n  \"\\ud800\": 2\n}"},
	{"[1,\"a\",null,true,false,{\"x\":[]}]", "[\n  1,\n  \"a\",\n  null,\n  true,\n  false,\n  {\n    \"x\": []\n  }\n]"},
}

func TestStoreRewriteMatchesNode(t *testing.T) {
	for _, g := range goldens {
		v, err := parseJSON(g.in)
		if err != nil {
			t.Errorf("%q: %v", g.in, err)
			continue
		}
		if got := stringify(v, ""); got != g.want {
			t.Errorf("%q:\n%s\nwant:\n%s", g.in, got, g.want)
		}
	}
}

func TestParseRejectsWhatJSONParseRejects(t *testing.T) {
	for _, in := range []string{"", "{", "{not json", "{\"a\":1,}", "{\"a\":1} x", "{'a':1}", "nul", "{\"a\":01}", "{\"a\":.5}", "{\"a\":\"\x01\"}", "{\"a\":\"\\x\"}", "// c\n{}", "{\"a\":NaN}", "{\"a\":+1}", "{\"a\":1e}", "{\"a\":\"\\u12\"}", "[1,]", "{\"a\" 1}", "{,}", "\ufeff{}", "\u00a0{}", "{\"a\":1}\u2028"} {
		if _, err := parseJSON(in); err == nil {
			t.Errorf("%q must be rejected", in)
		}
	}
}

func TestJSDecodeReplacesInvalidBytesLikeNode(t *testing.T) {
	for in, want := range map[string]string{
		"a\xffb":           "a\uFFFDb",
		"\xe2\x82x":        "\uFFFDx",
		"\xed\xa0\x80":     "\uFFFD\uFFFD\uFFFD",
		"\xf0\x9f\x98":     "\uFFFD",
		"\xf0\x9f\x98\x80": "\U0001F600",
		"\xc0\x80":         "\uFFFD\uFFFD",
		"\xe0\x80\x80":     "\uFFFD\uFFFD\uFFFD",
	} {
		if got := jsDecode([]byte(in)); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}
