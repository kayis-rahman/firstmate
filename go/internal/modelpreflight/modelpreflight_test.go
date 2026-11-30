package modelpreflight

import (
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	snapshot := []byte(`{"as_of":{"stale":false},"models":[
	 {"model":"v/bad","provider":"v","healthy":false,"health_status":"unhealthy","checked_age":"1h","evidence":"probe","synced_at":1000},
	 {"model":"w/slow","provider":"w","healthy":true,"ready":true,"checked_age":"2h","latency_ms":900,"latency_display":"900ms"},
	 {"model":"w/fast","provider":"w","healthy":true,"ready":true,"checked_age":"3h","latency_ms":100,"latency_display":"100ms"},
	 {"model":"v/idle","provider":"v","health_status":"unchecked","ready":true}]}`)
	for _, c := range []struct {
		model  string
		now    int64
		code   int
		expect string
	}{
		{"v/bad", 1001, 1, "healthiest alternative: w/fast (last probe healthy 3h, 100ms)"},
		{"v/idle", 1001, 0, ""},
		{"v/idle", 1000000, 0, "snapshot is 999000s old (bound 86400s, as_of.stale=false)"},
		{"v/absent", 1000000, 0, ""},
	} {
		var errOut strings.Builder
		code := Check(c.model, snapshot, c.now, "", &errOut)
		if code != c.code || (c.expect == "") != (errOut.Len() == 0) || !strings.Contains(errOut.String(), c.expect) {
			t.Errorf("%s at %d: got %d %q", c.model, c.now, code, errOut.String())
		}
	}
}

func TestCheckToleratesUnreadable(t *testing.T) {
	for _, snapshot := range []string{"", "not json", "{}", `{"models":{}}`, "[]"} {
		var errOut strings.Builder
		if code := Check("m", []byte(snapshot), 0, "", &errOut); code != 0 || !strings.Contains(errOut.String(), "no readable model snapshot") {
			t.Errorf("%q: got %d %q", snapshot, code, errOut.String())
		}
	}
}
