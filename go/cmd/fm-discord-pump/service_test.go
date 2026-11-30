package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// recordEnv turns a copy of this test binary into a stand-in for a launched
// loop: it records how it was started and stays up until killed.
const recordEnv = "PUMP_TEST_RECORD"

type started struct {
	Args  []string
	Env   []string
	Umask int
}

func TestMain(m *testing.M) {
	if out := os.Getenv(recordEnv); out != "" {
		mask := syscall.Umask(0)
		b, _ := json.Marshal(started{os.Args, os.Environ(), mask})
		_ = os.WriteFile(out+".new", b, 0o600)
		_ = os.Rename(out+".new", out)
		time.Sleep(time.Minute)
		return
	}
	os.Exit(m.Run())
}

// The launchd services and the live check with the built binary: each launcher
// becomes its loop, the token reaches only the relay's environment, and the
// check names exactly the loops that are down.
func TestLaunchersAndLiveCheck(t *testing.T) {
	// Built at run time so the copied test binary does not contain it.
	token := "token-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	user, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	discord := filepath.Join(user, ".firstmate-discord")
	dir := filepath.Join(discord, "home")
	pump := filepath.Join(t.TempDir(), "discord-pump")
	if out, err := exec.Command("go", "build", "-o", pump, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fake, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	relay := filepath.Join(dir, "bin", "go-pilot", "discord-relay")
	voice := filepath.Join(discord, "voice-staging", "watch-voice.sh")
	for _, path := range []string{relay, voice} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, fake, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	base := []string{"HOME=" + user, "PATH=" + os.Getenv("PATH")}

	command := func(env []string, args ...string) *exec.Cmd {
		c := exec.Command(pump, args...)
		c.Env = append(base[:len(base):len(base)], env...)
		return c
	}
	if out, err := command(nil, "relay", "-dir", dir).CombinedOutput(); err == nil || !strings.Contains(string(out), "discord-bot.env") {
		t.Fatalf("relay without a token file: %v %s", err, out)
	}
	envFile := filepath.Join(discord, "discord-bot.env")
	if err := os.WriteFile(envFile, []byte("export DISCORD_BOT_TOKEN='"+token+"'\nDISCORD_CHANNEL_ID=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	live := func() string {
		t.Helper()
		out, err := command(nil, "live", "-dir", dir).CombinedOutput()
		if err != nil {
			t.Fatalf("live: %v\n%s", err, out)
		}
		return string(out)
	}
	if got := live(); !strings.Contains(got, "text relay is down") || !strings.Contains(got, "voice bridge is down") ||
		!strings.Contains(got, "/com.firstmate.discord-go-relay") || !strings.Contains(got, "/com.firstmate.discord-watcher") {
		t.Fatalf("live with nothing running: %q", got)
	}

	// launch starts c and returns what the process it became saw.
	launch := func(c *exec.Cmd) (started, func()) {
		t.Helper()
		record := filepath.Join(t.TempDir(), "started.json")
		c.Env = append(c.Env, recordEnv+"="+record)
		var out strings.Builder
		c.Stdout, c.Stderr = &out, &out
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		stop := func() { _ = c.Process.Kill(); _ = c.Wait() }
		t.Cleanup(stop)
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if b, err := os.ReadFile(record); err == nil {
				var s started
				if err := json.Unmarshal(b, &s); err != nil {
					t.Fatal(err)
				}
				if out.Len() != 0 {
					t.Fatalf("the launcher printed %q", out.String())
				}
				return s, stop
			}
			if time.Now().After(deadline) {
				t.Fatalf("nothing was launched: %s", out.String())
			}
		}
	}
	values := func(env []string, name string) (found []string) {
		for _, v := range env {
			if value, ok := strings.CutPrefix(v, name+"="); ok {
				found = append(found, value)
			}
		}
		return found
	}
	want := func(s started, name string, w ...string) {
		t.Helper()
		if got := values(s.Env, name); strings.Join(got, ",") != strings.Join(w, ",") {
			t.Errorf("%s: %d values, want %d", name, len(got), len(w))
		}
	}

	inherited := []string{"FM_HOME=/elsewhere", "FM_STATE_OVERRIDE=/elsewhere", "DISCORD_BOT_TOKEN=stale", "HF_HOME=/models"}
	r, stopRelay := launch(command(inherited, "relay", "-dir", dir))
	if got := strings.Join(r.Args, " "); got != relay+" run" {
		t.Errorf("relay started as %q", got)
	}
	want(r, "FM_DISCORD_RELAY_TOKEN", token)
	want(r, "FM_HOME", dir)
	want(r, "FM_STATE_OVERRIDE")
	want(r, "DISCORD_BOT_TOKEN")
	if r.Umask != 0o077 {
		t.Errorf("relay umask %o", r.Umask)
	}
	if got := live(); strings.Contains(got, "text relay") || !strings.Contains(got, "voice bridge is down") {
		t.Fatalf("live with only the relay: %q", got)
	}

	v, _ := launch(command([]string{"FM_HOME=/elsewhere", "HF_HOME=/models"}, "voice", "-dir", dir))
	if got := strings.Join(v.Args, " "); got != voice {
		t.Errorf("voice started as %q", got)
	}
	want(v, "FM_HOME", dir)
	want(v, "HF_HOME", "/models")
	want(v, "FM_DISCORD_RELAY_TOKEN")

	// The bridge's real process is its Python relay, started by the script.
	python := exec.Command(voice, filepath.Join(discord, "voice-staging", "voice_relay.py"))
	python.Env = base
	launch(python)
	if got := live(); got != "" {
		t.Fatalf("live with both loops: %q", got)
	}
	stopRelay()
	if got := live(); !strings.Contains(got, "text relay is down") || strings.Contains(got, "voice bridge") {
		t.Fatalf("live after the relay stopped: %q", got)
	}

	// The token stays where it was read from.
	err = filepath.WalkDir(user, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == envFile {
			return err
		}
		b, err := os.ReadFile(path)
		if strings.Contains(string(b), token) {
			t.Errorf("the token was written to %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
