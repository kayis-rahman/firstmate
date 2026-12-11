package devinconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCanonicalNumber(t *testing.T) {
	for in, want := range map[string]string{
		"1E2": "1E+2", "1.0": "1.0", "0.1e-5": "0.000001", "-0": "-0", "1.5e300": "1.5E+300",
		"12.50": "12.50", "0e5": "0E+5", "100": "100", "1e-7": "1E-7", "-1.0E-10": "-1.0E-10",
	} {
		if got := canonicalNumber(in); got != want {
			t.Errorf("canonicalNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRoundTripKeepsOrder(t *testing.T) {
	docs, err := parseAll([]byte(`{"b":1,"a":[],"c":{},"b":3,"s":"\u007f\u0001é"}`))
	if err != nil || len(docs) != 1 {
		t.Fatalf("parse: %v %d", err, len(docs))
	}
	var sb strings.Builder
	render(&sb, docs[0], 0)
	want := "{\n  \"b\": 3,\n  \"a\": [],\n  \"c\": {},\n  \"s\": \"\\u007f\\u0001é\"\n}"
	if sb.String() != want {
		t.Fatalf("got %q want %q", sb.String(), want)
	}
}

func TestTransformRefusals(t *testing.T) {
	for _, src := range []string{"[1]", "{}{}", `{"hooks":"x"}`, `{"read_config_from":[]}`, `{"hooks":{"Stop":{}}}`} {
		docs, err := parseAll([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := transform(docs, "0", "a", "b", "c"); err == nil {
			t.Errorf("transform(%s) did not refuse", src)
		}
	}
}

func TestRunWritesPrivateConfig(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.json")
	os.WriteFile(src, []byte(`{"attribution":true,"hooks":{"Stop":[1]}}`), 0o644)
	var out, errb strings.Builder
	if rc := Run([]string{dir, "task.1", "7", src}, "/code/bin", "/home", "", &out, &errb); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errb.String())
	}
	target := filepath.Join(dir, "task.1.devin-config.json")
	fi, err := os.Stat(target)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("target %v %v", fi, err)
	}
	b, _ := os.ReadFile(target)
	for _, want := range []string{`"attribution": false`, `"claude": false`, `'/code/bin/fm-busy-event.sh' apply`, `--event session-end`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %q in %s", want, b)
		}
	}
	// Keeping trailers leaves the source attribution alone.
	if rc := Run([]string{dir, "task.1", "7", src}, "/code/bin", "/home", "1", &out, &errb); rc != 0 {
		t.Fatal(errb.String())
	}
	if b, _ := os.ReadFile(target); !strings.Contains(string(b), `"attribution": true`) {
		t.Errorf("attribution not kept: %s", b)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("temporary file left behind: %v", entries)
	}
}

func TestRunRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	var out, errb strings.Builder
	for _, args := range [][]string{{dir, "a b", "1"}, {dir + "/missing", "a", "1"}, {dir, "a"}} {
		if rc := Run(args, "/code/bin", "/home", "", &out, &errb); rc == 0 {
			t.Errorf("%v accepted", args)
		}
	}
}
