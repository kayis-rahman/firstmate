package frontdeskgate

import (
	"io"
	"strings"
	"testing"
)

func TestDelegated(t *testing.T) {
	for in, want := range map[string]bool{
		"Front desk request": true, "Front desk request: x\nbody": true, "Front desk request x\n": true,
		"Front desk requests": false, "Front desk\x00 request": false, " Front desk request": false, "hello\nFront desk request": false, "": false,
	} {
		if got := Delegated(strings.NewReader(in)); got != want {
			t.Errorf("%q: got %v", in, got)
		}
	}
}

func TestDelegatedLeavesBodyUnread(t *testing.T) {
	r := strings.NewReader("Front desk request\nbody")
	Delegated(r)
	if rest, _ := io.ReadAll(r); string(rest) != "body" {
		t.Errorf("rest %q", rest)
	}
}
