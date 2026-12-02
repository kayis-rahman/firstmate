package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/firstmate/firstmate/internal/discordrelay"
)

const (
	owner   = "1000000000000000001"
	channel = "3000000000000000003"
)

type fakeChat struct {
	msgs      []discordrelay.Message
	reactions []string
	replies   []string
	refuse    string // a parent id whose answers Discord rejects
}

func (f *fakeChat) Fetch(after string, _ int) (out []discordrelay.Message, err error) {
	for _, m := range f.msgs {
		if m.ID > after {
			out = append(out, m)
		}
	}
	return out, nil
}

func (f *fakeChat) Post(content, replyTo string, _ bool, _ string) (string, error) {
	if f.refuse != "" && replyTo == f.refuse {
		return "", errors.New("unknown message")
	}
	f.replies = append(f.replies, replyTo+" "+content)
	return "9000000000000000001", nil
}

func (f *fakeChat) React(id, emoji string) error {
	f.reactions = append(f.reactions, id+" "+emoji)
	return nil
}

func run(t *testing.T, env []string, name string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func must(t *testing.T, env []string, name string, args ...string) string {
	t.Helper()
	out, err := run(t, env, name, args...)
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return out
}

// The whole path with the real binaries and the real inbox wrapper: the relay
// sees only the private home, and the detached pump moves its calls across.
func TestRelayReachesTheInboxThroughADetachedPump(t *testing.T) {
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	resolved := func() string {
		d, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	home, private, stateDir := resolved(), resolved(), resolved()
	scripts, err := filepath.Glob(filepath.Join(repo, "bin", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"bin/go-pilot", "config", "state", "data"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range scripts {
		if filepath.Base(s) != "go-pilot" {
			if err := os.Symlink(s, filepath.Join(home, "bin", filepath.Base(s))); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range []string{"discord-pump", "discord-relay"} {
		build := exec.Command("go", "build", "-o", filepath.Join(home, "bin", "go-pilot", name), "./cmd/fm-"+name)
		build.Dir = filepath.Join(repo, "go")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, out)
		}
	}
	cfg, _ := json.Marshal(discordrelay.Config{Enabled: true, ChannelID: channel, OwnerID: owner, StateDir: stateDir})
	if err := os.WriteFile(filepath.Join(home, "config", "discord-relay.json"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}

	var env []string
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "FM_") {
			env = append(env, v)
		}
	}
	homeEnv := append(env[:len(env):len(env)], "FM_HOME="+home)
	pump := filepath.Join(home, "bin", "go-pilot", "discord-pump")
	inbox := filepath.Join(home, "bin", "fm-inbox.sh")
	standIn := filepath.Join(private, "bin", "fm-inbox.sh")
	must(t, env, pump, "sync", "-home", home, "-dir", private)

	scope := discordrelay.Scope{ChannelID: channel, OwnerID: owner, InboxHome: private}
	st, err := discordrelay.OpenStore(stateDir, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	chat := &fakeChat{msgs: []discordrelay.Message{{ID: "4000000000000000001", ChannelID: channel, AuthorID: owner, Content: "old", At: time.Now().Add(-time.Hour)}}}
	relay := &discordrelay.Relay{Chat: chat, Box: discordrelay.ExecInbox{Cmd: standIn, Home: private}, St: st, Now: time.Now}
	_ = relay.Tick() // baseline; the inbox is unreachable until the pump runs
	const msg, stranger = "4000000000000000002", "4000000000000000003"
	chat.msgs = append(chat.msgs,
		discordrelay.Message{ID: msg, ChannelID: channel, AuthorID: owner, Content: "ship it\nplease", At: time.Now()},
		discordrelay.Message{ID: stranger, ChannelID: channel, AuthorID: "2000000000000000002", Content: "not mine", At: time.Now()})

	// No pump, as after a reboot: seen, held, nothing in the inbox.
	if err := relay.Tick(); err == nil || !strings.Contains(err.Error(), "enqueue") {
		t.Fatalf("tick without a pump: %v", err)
	}
	if got := strings.Join(chat.reactions, ","); got != msg+" 👀" {
		t.Fatalf("reactions while held: %q", got)
	}
	notes := func() []string {
		found, err := filepath.Glob(filepath.Join(home, "state", "inbox", "*.note"))
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	if len(notes()) != 0 {
		t.Fatal("a note appeared without a pump")
	}

	pumpPids := func() (pids []int) {
		out, _ := exec.Command("pgrep", "-f", "run -home "+home+" -dir "+private).Output()
		for _, f := range strings.Fields(string(out)) {
			pid, _ := strconv.Atoi(f)
			pids = append(pids, pid)
		}
		return pids
	}
	stop := func() {
		for _, pid := range pumpPids() {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
		for deadline := time.Now().Add(5 * time.Second); len(pumpPids()) != 0 && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
	}
	t.Cleanup(stop)
	start := func() int {
		t.Helper()
		if out := must(t, env, pump, "start", "-home", home, "-dir", private); out != "" {
			t.Fatalf("a successful start must be silent, got %q", out)
		}
		pids := pumpPids()
		if len(pids) != 1 {
			t.Fatalf("pump processes: %v", pids)
		}
		return pids[0]
	}
	pid := start()
	if again := start(); again != pid {
		t.Fatalf("a second start replaced pump %d with %d", pid, again)
	}
	ids := strings.Fields(must(t, env, "ps", "-o", "ppid=,pgid=", "-p", strconv.Itoa(pid)))
	if len(ids) != 2 || ids[0] != "1" || ids[1] != strconv.Itoa(pid) {
		t.Fatalf("pump %d is not detached: ppid,pgid=%v", pid, ids)
	}

	for range 2 {
		if err := relay.Tick(); err != nil {
			t.Fatal(err)
		}
	}
	if n := notes(); len(n) != 1 {
		t.Fatalf("want exactly one note, got %v", n)
	}
	noteID := strings.TrimSuffix(filepath.Base(notes()[0]), ".note")
	if again, announced, err := relay.Box.Note("discord-"+msg, "ship it\nplease"); err != nil || !announced || again != noteID {
		t.Fatalf("replay gave %q %v %v, want %q", again, announced, err, noteID)
	}

	must(t, homeEnv, inbox, "reply", noteID, "aye")
	if err := relay.Tick(); err != nil {
		t.Fatal(err)
	}
	// The voice loop's own call, byte for byte the same replies as at home.
	replies := func(wrapper string, env []string) string {
		var r struct {
			Replies []json.RawMessage `json:"replies"`
		}
		out := must(t, env, "/bin/bash", wrapper, "receipts", "--all-pending", "--all-handled", "--all-replies")
		if err := json.Unmarshal([]byte(out), &r); err != nil || len(r.Replies) != 1 {
			t.Fatalf("receipts via %s: %v\n%s", wrapper, err, out)
		}
		return fmt.Sprintf("%s", r.Replies)
	}
	if got, want := replies(standIn, env), replies(inbox, homeEnv); got != want {
		t.Fatalf("stand-in replies %s, home replies %s", got, want)
	}
	if out, err := run(t, env, standIn, "drain", "--ack", noteID); err == nil || len(notes()) != 1 {
		t.Fatalf("an acknowledgement crossed from the private home: %v %s", err, out)
	}
	must(t, homeEnv, inbox, "drain", "--ack", noteID)
	for range 2 {
		if err := relay.Tick(); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(chat.replies, ","); got != msg+" aye" {
		t.Fatalf("threaded replies: %q", got)
	}
	if got := strings.Join(chat.reactions, ","); got != msg+" 👀,"+msg+" ✅" {
		t.Fatalf("reactions: %q", got)
	}

	// Nothing on the background side needs the home: deny it and run the same calls.
	if sandbox, err := exec.LookPath("sandbox-exec"); err == nil {
		profile := fmt.Sprintf(`(version 1)(allow default)(deny file-read* file-write* (subpath %q))`, home)
		if out, err := run(t, homeEnv, sandbox, "-p", profile, "/bin/cat", inbox); err == nil {
			t.Fatalf("the sandbox did not deny the home: %s", out)
		}
		must(t, env, sandbox, "-p", profile, "/bin/bash", standIn, "receipts", "--all-handled")
		privateEnv := append(env[:len(env):len(env)], "FM_HOME="+private)
		must(t, privateEnv, sandbox, "-p", profile, filepath.Join(private, "bin", "go-pilot", "discord-relay"),
			"emit", "-kind", "blocker", "-id", "sandboxed", "queued from the private home")
	} else {
		t.Log("sandbox-exec unavailable; protected-folder denial not exercised")
	}

	// The reply records are lost and the numbering starts over: the next
	// answer must still reach the captain.
	if err := os.RemoveAll(filepath.Join(home, "state", "inbox", ".replies")); err != nil {
		t.Fatal(err)
	}
	const later = "4000000000000000004"
	chat.msgs = append(chat.msgs, discordrelay.Message{ID: later, ChannelID: channel, AuthorID: owner, Content: "again", At: time.Now()})
	if err := relay.Tick(); err != nil {
		t.Fatal(err)
	}
	laterNote, _, err := relay.Box.Note("discord-"+later, "again")
	if err != nil {
		t.Fatal(err)
	}
	must(t, homeEnv, inbox, "reply", laterNote, "still here")
	if err := relay.Tick(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(chat.replies, ","); !strings.Contains(got, later+" still here") || strings.Count(got, msg+" aye") != 1 {
		t.Fatalf("replies after the numbering restarted: %q", got)
	}

	// A reply Discord keeps refusing reaches firstmate's inbox through the pump.
	const refused = "4000000000000000005"
	chat.msgs = append(chat.msgs, discordrelay.Message{ID: refused, ChannelID: channel, AuthorID: owner, Content: "and?", At: time.Now()})
	if err := relay.Tick(); err != nil {
		t.Fatal(err)
	}
	refusedNote, _, err := relay.Box.Note("discord-"+refused, "and?")
	if err != nil {
		t.Fatal(err)
	}
	must(t, homeEnv, inbox, "reply", refusedNote, "never lands")
	chat.refuse = refused
	before := len(notes())
	_ = relay.Tick()
	relay.Now = func() time.Time { return time.Now().Add(time.Hour) }
	if err := relay.Tick(); err == nil || strings.Contains(err.Error(), "report unsent") {
		t.Fatalf("tick with a refused reply: %v", err)
	}
	if n := notes(); len(n) != before+1 {
		t.Fatalf("want one inbox notice for the unsent reply, got %d new", len(n)-before)
	}
	relay.Now, chat.refuse = time.Now, ""
	if err := relay.Tick(); err != nil {
		t.Fatal(err)
	}

	// A dead pump is replaced by the next check.
	stop()
	if _, err := run(t, env, standIn, "receipts"); err == nil {
		t.Fatal("the stand-in answered with no pump")
	}
	if next := start(); next == pid {
		t.Fatalf("pump %d was not restarted", pid)
	}
}
