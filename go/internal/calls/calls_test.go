package calls

import (
	"encoding/json"
	"strings"
	"testing"
)

const fixture = `{"schema":"fm-bearings.v1","decisions_open":[
  {"id":"a","owner":"(main)","question":"Parked one: revisit next month"},
  {"id":"b","owner":"(main)","question":"  Ship it:\n\tpick   A or B "},
  {"id":"mate/c","key":"c","owner":"mate","question":"Store page: do it AFTER TestFlight"},
  {"id":"mate/d","key":"d","owner":"mate","question":"Parking layout: lateral or deferral, after this?"}
]}`

func render(t *testing.T, snapshot string, all bool) string {
	t.Helper()
	var out strings.Builder
	if err := Render(&out, []byte(snapshot), all); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestRenderHidesParkedCalls(t *testing.T) {
	want := "1|(main)|b|Ship it: pick A or B\n" +
		"2|mate|mate/d|Parking layout: lateral or deferral, after this?\n" +
		"# open=4 shown=2 parked_hidden=2\n"
	if got := render(t, fixture, false); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderAllListsLiveThenParked(t *testing.T) {
	want := "1|(main)|b|Ship it: pick A or B\n" +
		"2|mate|mate/d|Parking layout: lateral or deferral, after this?\n" +
		"3|(main)|a|Parked one: revisit next month\n" +
		"4|mate|mate/c|Store page: do it AFTER TestFlight\n" +
		"# open=4 shown=4 parked_hidden=0\n"
	if got := render(t, fixture, true); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestParkedWording(t *testing.T) {
	for _, q := range []string{"later", "Park it", "PARKED", "defer", "deferred", "deffer", "revisit",
		"superseded", "after iOS", "after testflight", "after the release", "after iPhone"} {
		if !parked.MatchString(q) {
			t.Errorf("%q should be parked", q)
		}
	}
	for _, q := range []string{"lateral", "parking", "deferral", "revisited", "after theme", "hereafter the", "after this"} {
		if parked.MatchString(q) {
			t.Errorf("%q should be live", q)
		}
	}
}

func TestRenderCutsQuestionAfterMatching(t *testing.T) {
	long := strings.Repeat("é", 300)
	snapshot := func(q string) string {
		b, err := json.Marshal(map[string]any{"decisions_open": []map[string]string{{"id": "x", "owner": "(main)", "question": q}}})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	want := "1|(main)|x|" + strings.Repeat("é", 240) + "\n# open=1 shown=1 parked_hidden=0\n"
	if got := render(t, snapshot(long), false); got != want {
		t.Fatalf("got:\n%s", got)
	}
	want = "# open=1 shown=0 parked_hidden=1\n"
	if got := render(t, snapshot(long+" later"), false); got != want {
		t.Fatalf("got:\n%s", got)
	}
}

func TestRenderEmptyAndInvalid(t *testing.T) {
	if got := render(t, `{"decisions_open":[]}`, false); got != "# open=0 shown=0 parked_hidden=0\n" {
		t.Fatalf("got:\n%s", got)
	}
	for _, snapshot := range []string{"", "not json", "{}", `{"decisions_open":null}`} {
		var out strings.Builder
		if err := Render(&out, []byte(snapshot), false); err == nil || out.Len() != 0 {
			t.Errorf("%q: err=%v out=%q", snapshot, err, out.String())
		}
	}
}
