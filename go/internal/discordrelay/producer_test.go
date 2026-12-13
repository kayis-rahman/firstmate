package discordrelay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStatusEventKinds(t *testing.T) {
	for line, want := range map[string]string{
		"needs-decision [at=1] [key=k]: pick A or B":              "decision",
		"needs-decision: Claude account needs a login":            "login",
		"blocked [at=1]: gh credentials expired":                  "login",
		"blocked [key=x] [at=1]: build host is full":              "blocker",
		"done: PR https://github.com/o/r/pull/9 checks green":     "review-ready",
		"done [at=1]: report written":                             "routine",
		"working [at=1]: fixed the login page":                    "routine",
		"resolved [at=1] [key=k]: answered":                       "routine",
		"paused [at=1]: waiting on CI":                            "routine",
		"failed: tests red":                                       "routine",
		"needs-decision [at='1'] [key=k]: see http://host:4387/x": "decision",
	} {
		if e, ok := statusEvent("task-1", line); !ok || e.Kind != want {
			t.Errorf("%q: got %q ok=%v, want %q", line, e.Kind, ok, want)
		}
	}
	if _, ok := statusEvent("task-1", "some free text: not a status"); ok {
		t.Error("a line without a status verb became an event")
	}
	e, _ := statusEvent("task-1", "blocked [key=k]: sign in at https://u:hunter22secret@host/x?code=abc123def and code is WXYZ-9911")
	for _, secret := range []string{"hunter22secret", "abc123def", "WXYZ-9911"} {
		if strings.Contains(e.Text, secret) {
			t.Errorf("secret %q reached the event text %q", secret, e.Text)
		}
	}
}

// producerRig is a relay rig whose inbox home has status files and a config.
func producerRig(t *testing.T) (*rig, func(task, line string), func() error) {
	g := newRig(t)
	g.baseline()
	home := g.dir
	for _, d := range []string{"state", "config"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Config{Enabled: true, StatusEvents: true, ChannelID: channel, OwnerID: owner, StateDir: g.dir}
	b, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(home, "config", "discord-relay.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	write := func(task, line string) {
		f, err := os.OpenFile(filepath.Join(home, "state", task+".status"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	return g, write, func() error { return Feed(home, home) }
}

func (g *rig) contents() []string {
	var out []string
	for _, p := range g.f.postsSnapshot() {
		out = append(out, p.Content)
	}
	return out
}

func TestStatusFilesFeedAlertsAndDigestAcrossRestart(t *testing.T) {
	g, write, feed := producerRig(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	write("old", "blocked: before it was enabled\n")
	must(feed()) // baseline
	g.tick()
	if n := len(g.contents()); n != 0 {
		t.Fatalf("history was replayed: %v", g.contents())
	}

	write("a", "working: step one\nworking: step two\nneeds-decision [key=k]: pick one\nworking: half")
	must(feed())
	g.tick()
	if got := g.contents(); len(got) != 1 || !strings.Contains(got[0], "decision - a: pick one") {
		t.Fatalf("urgent alert: %v", got)
	}

	// A crash after the spool was written but before the cursor moved replays
	// the same lines; nothing is sent twice.
	must(os.WriteFile(filepath.Join(g.dir, "producer.json"), []byte("{}"), 0o600))
	must(feed())
	g.open()
	g.now = g.now.Add(9 * time.Minute)
	g.tick()
	for _, c := range g.contents() {
		if strings.Contains(c, "Digest") {
			t.Fatalf("digest sent early: %v", g.contents())
		}
	}
	g.now = g.now.Add(2 * time.Minute)
	g.tick()
	var digests []string
	for _, c := range g.contents() {
		if strings.Contains(c, "Digest") {
			digests = append(digests, c)
		}
	}
	if len(digests) != 1 || !strings.Contains(digests[0], "a - working: step two (+1 earlier)") || strings.Contains(digests[0], "half") {
		t.Fatalf("digest: %q", digests)
	}
	before := len(g.contents())
	g.now = g.now.Add(30 * time.Minute)
	must(feed())
	g.tick()
	g.tick()
	if len(g.contents()) != before {
		t.Fatalf("sent again with nothing new: %v", g.contents()[before:])
	}
}

func TestResolvedStatusCancelsReminderAndStaleAlert(t *testing.T) {
	g, write, feed := producerRig(t)
	if err := feed(); err != nil {
		t.Fatal(err)
	}
	write("a", "blocked [key=k]: host full\n")
	if err := feed(); err != nil {
		t.Fatal(err)
	}
	g.tick()
	write("a", "resolved [key=k]: cleared\n")
	write("b", "needs-decision [key=z]: pick\nresolved [key=z]: picked\n")
	if err := feed(); err != nil {
		t.Fatal(err)
	}
	g.tick()
	g.now = g.now.Add(3 * time.Minute)
	g.tick()
	g.tick()
	got := g.contents()
	if len(got) != 1 || !strings.Contains(got[0], "blocker - a: host full") {
		t.Fatalf("want only the first alert, got %v", got)
	}
}

func TestAwayAlertsFeedOnlyWhileAwayAndOnlyUrgent(t *testing.T) {
	g, write, _ := producerRig(t)
	home := g.dir
	cfg := Config{Enabled: true, AwayAlerts: true, ChannelID: channel, OwnerID: owner, StateDir: g.dir}
	b, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(home, "config", "discord-relay.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	feed := func() {
		t.Helper()
		if err := Feed(home, home); err != nil {
			t.Fatal(err)
		}
		g.tick()
	}
	away := filepath.Join(home, "state", ".afk-contract")
	write("a", "needs-decision [key=k]: not away yet\n")
	feed()
	if len(g.contents()) != 0 {
		t.Fatalf("posted while present: %v", g.contents())
	}
	if err := os.WriteFile(away, []byte("version: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	feed() // baseline at the away entry
	write("a", "working: step\nblocked [key=b]: host full\ndone: PR https://github.com/o/r/pull/9 green\n")
	feed()
	got := g.contents()
	if len(got) != 2 || !strings.Contains(got[0], "blocker - a: host full") || !strings.Contains(got[1], "review-ready") {
		t.Fatalf("away alerts: %v", got)
	}
	if err := os.WriteFile(away, []byte("version: 2\nmode: quiet\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	write("a", "needs-decision [key=q]: quiet\n")
	feed()
	if len(g.contents()) != 2 {
		t.Fatalf("posted in quiet mode: %v", g.contents())
	}
}
