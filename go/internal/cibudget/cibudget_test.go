package cibudget

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWarnsOnSlowLanesAndLint(t *testing.T) {
	dir := t.TempDir()
	agg := write(t, dir, "agg.json", `{"lanes":[{"selection":"lane=slow;x","summary":{"duration_ms":1200000}},{"selection":"fast","summary":{"duration_ms":1199999}},{"path":"p","summary":{"duration_ms":"2400000"}}]}`)
	lint := filepath.Join(dir, "lint")
	os.Mkdir(lint, 0o755)
	write(t, lint, "a.tsv", "partition\tp1\nwall_seconds\t1300\n")
	write(t, lint, "b.roots.tsv", "wall_seconds\t9999\n")
	var out, errb strings.Builder
	if rc := Run([]string{agg, lint}, true, &out, &errb); rc != 0 {
		t.Fatalf("rc %d", rc)
	}
	want := "fm-ci-budget-warn: warning: lane slow command time was 20.0 minutes, above the 20-minute healthy budget\n" +
		"fm-ci-budget-warn: warning: lane p command time was 40.0 minutes, above the 20-minute healthy budget\n" +
		"fm-ci-budget-warn: warning: lint partition p1 command time was 21.7 minutes, above the 20-minute healthy budget\n"
	if errb.String() != want {
		t.Fatalf("stderr %q", errb.String())
	}
	if n := strings.Count(out.String(), "::warning title=CI budget::"); n != 3 {
		t.Fatalf("annotations %d in %q", n, out.String())
	}
}

func TestMissingAndUnreadableInputsStillExitZero(t *testing.T) {
	dir := t.TempDir()
	var out, errb strings.Builder
	if rc := Run([]string{filepath.Join(dir, "nope.json")}, false, &out, &errb); rc != 0 || !strings.Contains(errb.String(), "no aggregate timing JSON") {
		t.Fatalf("rc %d %q", rc, errb.String())
	}
	errb.Reset()
	if rc := Run([]string{write(t, dir, "bad.json", "{")}, false, &out, &errb); rc != 0 || !strings.Contains(errb.String(), "could not parse") {
		t.Fatalf("rc %d %q", rc, errb.String())
	}
}

func TestUsageErrors(t *testing.T) {
	var out, errb strings.Builder
	for _, args := range [][]string{nil, {"--bogus"}, {"a", "b", "c"}, {"--"}} {
		if rc := Run(args, false, &out, &errb); rc != 2 {
			t.Errorf("%v -> %d", args, rc)
		}
	}
	if rc := Run([]string{"--help"}, false, &out, &errb); rc != 0 {
		t.Errorf("help rc %d", rc)
	}
}

func TestPythonShapes(t *testing.T) {
	for in, want := range map[string]string{
		"1e16": "1e+16", "0.00001": "1e-05", "1500.5": "1500.5", "100.0": "100.0", "1e22": "1e+22",
	} {
		v, err := parsePyJSON(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := pyStr(v); got != want {
			t.Errorf("str(%s) = %s, want %s", in, got, want)
		}
	}
	v, _ := parsePyJSON(`{"a":["x'y",{"k":null}],"b":true}`)
	if got, want := pyStr(v), `{'a': ["x'y", {'k': None}], 'b': True}`; got != want {
		t.Errorf("repr %s want %s", got, want)
	}
	for in, ok := range map[string]bool{" 1_000 ": true, "+5": true, "1__0": false, "_1": false, "1e3": false, "0x1": false, "": false} {
		if _, res := parsePyIntString(in); (res == intOK) != ok {
			t.Errorf("int(%q) ok=%v want %v", in, res == intOK, ok)
		}
	}
}

func TestReadFieldsAndAwkNum(t *testing.T) {
	k, s, d := readFields("LANE\ta\tb\t5\t")
	if k != "LANE" || s != "a" || d != "b\t5" {
		t.Fatalf("%q %q %q", k, s, d)
	}
	if awkNum("12abc") != 12 || awkNum("1.2.3") != 1.2 || awkNum(".") != 0 || awkNum("x") != 0 {
		t.Fatal("awkNum")
	}
}
