package tccprompt

import (
	"path/filepath"
	"strings"
	"testing"
)

const ps = `  101     05:00 /sbin/launchd
  202       00:45 /System/Library/CoreServices/UserNotificationCenter.app/Contents/MacOS/UserNotificationCenter
  303    01:02:03 /usr/libexec/universalaccessAuthWarn
  404       00:10 /usr/bin/other
  505       00:05 /System/Library/CoreServices/UserNotificationCenter.app/Contents/MacOS/UserNotificationCenter
`

func TestParseEtime(t *testing.T) {
	for in, want := range map[string]int{"00:45": 45, "01:02:03": 3723, "2-00:00:01": 172801} {
		if got, ok := ParseEtime(in); !ok || got != want {
			t.Errorf("ParseEtime(%q)=%d,%v want %d", in, got, ok, want)
		}
	}
	if _, ok := ParseEtime("junk"); ok {
		t.Error("junk parsed")
	}
}

func TestCheckAlertsOnceForOldPromptsOnly(t *testing.T) {
	rec := filepath.Join(t.TempDir(), ".tcc-prompt")
	first := Check(ps, rec, 30)
	if len(first) != 2 || !strings.Contains(first[0], "pid 303") || !strings.Contains(first[1], "pid 202") {
		t.Fatalf("first=%v", first)
	}
	if again := Check(ps, rec, 30); len(again) != 0 {
		t.Fatalf("repeat alerted: %v", again)
	}
	// Answered prompts clear the record, so a new prompt alerts again.
	if none := Check("  1 00:01 /x\n", rec, 30); len(none) != 0 {
		t.Fatalf("none=%v", none)
	}
	if again := Check(ps, rec, 30); len(again) != 2 {
		t.Fatalf("after clear=%v", again)
	}
}
