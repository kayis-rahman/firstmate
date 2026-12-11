package hygiene

import (
	"reflect"
	"testing"
	"time"
)

func TestParseEtime(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"00:05":       5 * time.Second,
		"12:34":       12*time.Minute + 34*time.Second,
		"1:02:03":     time.Hour + 2*time.Minute + 3*time.Second,
		"2-03:04:05":  48*time.Hour + 3*time.Hour + 4*time.Minute + 5*time.Second,
		"13-00:00:01": 13*24*time.Hour + time.Second,
	} {
		if got, ok := parseEtime(in); !ok || got != want {
			t.Errorf("%s: got %v %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "5", "a:b", "1-2", "1:2:3:4", "-1:00"} {
		if _, ok := parseEtime(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestParseProcs(t *testing.T) {
	out := "  101     1 2-03:04:05   0:10.50 npm exec @coding-solo/godot-mcp\n" +
		"bash /plain/line/without/columns\n" +
		"  202   101    00:09   0:00.01 /Applications/Xcode 16.app/Contents/Developer/usr/bin/xcodebuild -project /p/W.xcodeproj\n"
	got := ParseProcs(out)
	want := []psProc{
		{101, 1, 51*time.Hour + 4*time.Minute + 5*time.Second, "0:10.50", "npm exec @coding-solo/godot-mcp"},
		{202, 101, 9 * time.Second, "0:00.01", "/Applications/Xcode 16.app/Contents/Developer/usr/bin/xcodebuild -project /p/W.xcodeproj"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestExeBase(t *testing.T) {
	for cmd, want := range map[string]string{
		"/usr/bin/xcodebuild -project X": "xcodebuild",
		"xcodebuild test":                "xcodebuild",
		"/Applications/Xcode 16.app/Contents/Developer/usr/bin/xcodebuild build": "xcodebuild",
		"bash -c /usr/bin/xcodebuild x":                                          "bash",
		"node /a/b/xcodebuild_wrapper.js":                                        "xcodebuild_wrapper.js",
		"claude --prompt run xcodebuild":                                         "claude",
	} {
		if got := exeBase(cmd); got != want {
			t.Errorf("%q: got %q want %q", cmd, got, want)
		}
	}
}
