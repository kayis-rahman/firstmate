package updategocheck

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPortedTool(t *testing.T) {
	doc := "| bin/fm-a.sh | 1 | executed | helper | ported (full parity) |\n" +
		"| bin/fm-b.sh | 1 | executed | helper | shell |\n| bin/fm-c.sh | 1 | executed | helper | direct-go |\n"
	for script, want := range map[string]string{"bin/fm-a.sh": "a", "bin/fm-b.sh": "", "bin/fm-c.sh": "c", "bin/fm-d.sh": ""} {
		if got, ok := portedTool(doc, script); got != want || ok != (want != "") {
			t.Errorf("%s: got %q %v", script, got, ok)
		}
	}
}

func TestDisable(t *testing.T) {
	config := filepath.Join(t.TempDir(), "go-pilot")
	if err := os.WriteFile(config, []byte("# c\na\nab\na"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !disable(config, "a") || disable(config, "a") {
		t.Fatal("disable should succeed exactly once")
	}
	if got, _ := os.ReadFile(config); string(got) != "# c\nab\n" {
		t.Errorf("config %q", got)
	}
}
