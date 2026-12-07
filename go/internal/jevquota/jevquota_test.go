package jevquota

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func f(v float64) *float64 { return &v }

var noon = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

func TestEvaluateNormal(t *testing.T) {
	r := Reading{FiveHour: f(100), Weekly: f(98), WeeklyResetsAt: noon.Add(100 * time.Hour)}
	d := Evaluate(DefaultConfig(), r, Day{}, noon)
	if !d.Allow || d.State != StateOK {
		t.Fatalf("want ok, got %+v", d)
	}
	// 98% over ceil(100h/24)=5 days
	if d.Day.ShareLimit < 19.5 || d.Day.ShareLimit > 19.7 {
		t.Fatalf("share limit %v", d.Day.ShareLimit)
	}
}

func TestEvaluateUnderFloor(t *testing.T) {
	cases := []struct {
		name  string
		r     Reading
		state string
	}{
		{"five hour", Reading{FiveHour: f(19.9), Weekly: f(90)}, StateFiveHourLow},
		{"weekly", Reading{FiveHour: f(90), Weekly: f(19)}, StateWeeklyLow},
	}
	for _, c := range cases {
		d := Evaluate(DefaultConfig(), c.r, Day{}, noon)
		if d.Allow || d.State != c.state {
			t.Fatalf("%s: got %+v", c.name, d)
		}
	}
	// exactly at the floor is still allowed
	if d := Evaluate(DefaultConfig(), Reading{FiveHour: f(20), Weekly: f(20)}, Day{}, noon); !d.Allow {
		t.Fatalf("at floor should allow: %+v", d)
	}
}

func TestEvaluateDailyShareSpent(t *testing.T) {
	resets := noon.Add(100 * time.Hour)
	d := Evaluate(DefaultConfig(), Reading{FiveHour: f(100), Weekly: f(80), WeeklyResetsAt: resets}, Day{}, noon)
	if !d.Allow {
		t.Fatalf("first call: %+v", d)
	}
	// Weekly dropped 16 points since the baseline; share is 80/5=16.
	d2 := Evaluate(DefaultConfig(), Reading{FiveHour: f(100), Weekly: f(64), WeeklyResetsAt: resets}, d.Day, noon.Add(time.Hour))
	if d2.Allow || d2.State != StateDailySpent {
		t.Fatalf("want daily spent, got %+v", d2)
	}
	// Next day: fresh baseline allows again.
	d3 := Evaluate(DefaultConfig(), Reading{FiveHour: f(100), Weekly: f(64), WeeklyResetsAt: resets}, d2.Day, noon.Add(24*time.Hour))
	if !d3.Allow {
		t.Fatalf("next day should allow: %+v", d3)
	}
	// Weekly reset (remaining rises) also starts a fresh baseline.
	d4 := Evaluate(DefaultConfig(), Reading{FiveHour: f(100), Weekly: f(100), WeeklyResetsAt: resets}, d2.Day, noon.Add(time.Hour))
	if !d4.Allow {
		t.Fatalf("weekly reset should allow: %+v", d4)
	}
}

func TestEvaluateConfiguredShareAndMissingReset(t *testing.T) {
	cfg, warns := ParseConfig("floor_percent=30\ndaily_share=5\n# c\nbogus=1\n")
	if cfg.FloorPercent != 30 || cfg.DailyShare != 5 || len(warns) != 1 {
		t.Fatalf("cfg %+v warns %v", cfg, warns)
	}
	d := Evaluate(cfg, Reading{Weekly: f(90)}, Day{}, noon)
	if d.Day.ShareLimit != 5 {
		t.Fatalf("share %v", d.Day.ShareLimit)
	}
	// Missing resetsAt falls back to 7 days.
	d = Evaluate(DefaultConfig(), Reading{Weekly: f(70)}, Day{}, noon)
	if d.Day.ShareLimit != 10 {
		t.Fatalf("fallback share %v", d.Day.ShareLimit)
	}
}

func TestEvaluateUnknown(t *testing.T) {
	d := Evaluate(DefaultConfig(), Reading{}, Day{}, noon)
	if !d.Allow || d.State != StateUnknown {
		t.Fatalf("%+v", d)
	}
}

func TestParseQuotaJSON(t *testing.T) {
	js := `{"providers":[{"provider":"claude","windows":[]},{"provider":"commandcode","windows":[
	{"id":"five_hour","percentRemaining":100,"resetsAt":"2026-12-07T03:10:13.212Z"},
	{"id":"weekly","percentRemaining":98,"resetsAt":"2026-12-11T16:01:24.854Z"}]}]}`
	r, err := ParseQuotaJSON([]byte(js))
	if err != nil || *r.FiveHour != 100 || *r.Weekly != 98 || r.WeeklyResetsAt.IsZero() {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := ParseQuotaJSON([]byte(`{"providers":[]}`)); err == nil {
		t.Fatal("want error for missing provider")
	}
}

func fakeQuota(t *testing.T, dir, five, weekly string) string {
	t.Helper()
	p := filepath.Join(dir, "quota-axi")
	body := "#!/bin/sh\necho x >> " + filepath.Join(dir, "calls") + "\ncat <<'EOF'\n" +
		`{"providers":[{"provider":"commandcode","windows":[{"id":"five_hour","percentRemaining":` + five +
		`},{"id":"weekly","percentRemaining":` + weekly + `,"resetsAt":"2026-12-11T16:00:00Z"}]}]}` + "\nEOF\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckCachesAndLogsOnlyStateChanges(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	env := Env{ConfigDir: filepath.Join(dir, "config"), StateDir: state, QuotaBin: fakeQuota(t, dir, "100", "98"), Now: noon}
	allow, notice := Check(env)
	if !allow || !strings.Contains(notice, "ok") {
		t.Fatalf("first: %v %q", allow, notice)
	}
	allow, notice = Check(env)
	if !allow || notice != "" {
		t.Fatalf("second call must be silent: %v %q", allow, notice)
	}
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if n := strings.Count(string(calls), "x"); n != 1 {
		t.Fatalf("quota-axi ran %d times, want 1 (cache)", n)
	}
	// After the cache expires and the 5-hour window drops, one state change is logged.
	env.QuotaBin = fakeQuota(t, dir, "10", "98")
	env.Now = noon.Add(10 * time.Minute)
	allow, notice = Check(env)
	if allow || !strings.Contains(notice, StateFiveHourLow) {
		t.Fatalf("floor: %v %q", allow, notice)
	}
	allow, notice = Check(env)
	if allow || notice != "" {
		t.Fatalf("repeat refusal must be silent: %v %q", allow, notice)
	}
	log, _ := os.ReadFile(filepath.Join(state, logName))
	if n := strings.Count(string(log), "\n"); n != 2 {
		t.Fatalf("log lines %d: %s", n, log)
	}
}

func TestCheckUnknownKeepsCalling(t *testing.T) {
	dir := t.TempDir()
	env := Env{ConfigDir: dir, StateDir: filepath.Join(dir, "state"), QuotaBin: filepath.Join(dir, "missing"), Now: noon}
	allow, notice := Check(env)
	if !allow || !strings.Contains(notice, StateUnknown) {
		t.Fatalf("%v %q", allow, notice)
	}
	if allow, notice = Check(env); !allow || notice != "" {
		t.Fatalf("repeat unknown must be silent: %v %q", allow, notice)
	}
}
