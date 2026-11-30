package lavishhealth

import (
	"strings"
	"testing"
	"time"
)

func TestShutdownsSince(t *testing.T) {
	line := " shutting down: shutdown-request\n"
	log := "2026-01-01T09:00:00Z" + line + "2026-01-01T11:00:00Z" + line +
		"2026-01-01T11:30:00Z other\n2026-01-01T11:59:00Z shutting down: shutdown-request"
	if n := shutdownsSince(strings.NewReader(log), "2026-01-01T10:00:00"); n != 2 {
		t.Fatalf("got %d, want 2", n)
	}
}

func TestRunUnavailable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var out strings.Builder
	if code := Run("1", "/nonexistent/log", time.Now(), &out, &out); code != 1 {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"loopback port 1", "log is unavailable", "LAVISH_AXI_HOST=<LAN-IP>"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %q", want, out.String())
		}
	}
}
