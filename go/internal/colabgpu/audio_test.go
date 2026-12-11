package colabgpu

import (
	"archive/zip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseClips(t *testing.T) {
	good := "# comment\n\nwool_bed\tcalm, warm piano\t30\t7\nsting\tupbeat\t15.5\t0\n"
	clips, err := ParseClips(strings.NewReader(good), 5, 300)
	if err != nil || len(clips) != 2 || clips[0].Prompt != "calm, warm piano" || clips[1].Seconds != 15.5 || clips[0].Seed != 7 {
		t.Fatalf("got %+v, %v", clips, err)
	}
	for name, in := range map[string]string{
		"empty":        "# nothing\n",
		"fields":       "a\tp\t10\n",
		"bad name":     "../a\tp\t10\t1\n",
		"duplicate":    "a\tp\t10\t1\na\tq\t10\t1\n",
		"too short":    "a\tp\t1\t1\n",
		"too long":     "a\tp\t301\t1\n",
		"negative id":  "a\tp\t10\t-1\n",
		"empty prompt": "a\t \t10\t1\n",
	} {
		if _, err := ParseClips(strings.NewReader(in), 5, 300); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func makeZip(t *testing.T, files map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "out.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for n, c := range files {
		w, _ := zw.Create(n)
		_, _ = w.Write([]byte(c))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	return p
}

func TestUnpackClipsMergesProvenance(t *testing.T) {
	out := t.TempDir()
	head := "file\tmodel\n"
	first := makeZip(t, map[string]string{"a.wav": "A1", "b.wav": "B1", "../evil.wav": "x", ProvenanceFile: head + "a.wav\tm1\nb.wav\tm1\n"})
	if err := UnpackClips(first, out, []Clip{{Name: "a"}, {Name: "b"}}); err != nil {
		t.Fatal(err)
	}
	second := makeZip(t, map[string]string{"a.wav": "A2", ProvenanceFile: head + "a.wav\tm2\n"})
	if err := UnpackClips(second, out, []Clip{{Name: "a"}}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(out, "a.wav"))
	prov, _ := os.ReadFile(filepath.Join(out, ProvenanceFile))
	if string(got) != "A2" || string(prov) != head+"b.wav\tm1\na.wav\tm2\n" {
		t.Fatalf("a.wav=%q provenance=%q", got, prov)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(out), "evil.wav")); err == nil {
		t.Fatal("archive escaped the output folder")
	}
	missing := makeZip(t, map[string]string{ProvenanceFile: head})
	if err := UnpackClips(missing, out, []Clip{{Name: "zzz"}}); err == nil {
		t.Fatal("a missing clip must be an error")
	}
}

func TestCheckStableAudioAccess(t *testing.T) {
	const token = "hf_abcdefghijklmnopqrstuvwxyz0123"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()
	if err := CheckStableAudioAccess(context.Background(), token, srv.URL); err != nil {
		t.Fatal(err)
	}
	err := CheckStableAudioAccess(context.Background(), "hf_wrongwrongwrongwrongwrong", srv.URL)
	if err == nil || !strings.Contains(err.Error(), StableAudioPage) || strings.Contains(err.Error(), "wrongwrong") {
		t.Fatalf("want a refusal naming the licence page and no token, got %v", err)
	}
	if got := redact("failed with hf_abcdefghijklmnopqrstuvwxyz0123 in it"); strings.Contains(got, "abcdefgh") {
		t.Fatalf("token not redacted: %s", got)
	}
}
