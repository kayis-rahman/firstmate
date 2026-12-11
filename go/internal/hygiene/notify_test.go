package hygiene

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An inherited FM_WAKE_QUEUE pointing at another home must not capture the
// disk-low wake: only the sweep's own home receives it.
func TestNotifyLowDiskIgnoresInheritedQueue(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	e, _ := testEnv(t, false)
	e.root = root
	e.state = filepath.Join(e.home, "state")
	if err := os.MkdirAll(e.state, 0o755); err != nil {
		t.Fatal(err)
	}
	e.thresholds = []Threshold{{"/", 10000000}}
	other := t.TempDir()
	t.Setenv("FM_WAKE_QUEUE", filepath.Join(other, ".wake-queue"))
	t.Setenv("FM_WAKE_QUEUE_LOCK", filepath.Join(other, ".wake-queue.lock"))
	t.Setenv("STATE", other)

	e.notifyLowDisk()

	if ents, _ := os.ReadDir(other); len(ents) != 0 {
		t.Errorf("other home received files: %v", ents)
	}
	b, err := os.ReadFile(filepath.Join(e.state, ".wake-queue"))
	if err != nil {
		t.Fatalf("lab queue missing: %v", err)
	}
	if n := strings.Count(string(b), "disk low"); n != 1 {
		t.Errorf("want exactly one disk-low wake, got %d:\n%s", n, b)
	}
}
