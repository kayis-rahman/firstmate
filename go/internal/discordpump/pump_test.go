package discordpump

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOnlyTheLoopsInboxCallsCross(t *testing.T) {
	for _, ok := range []string{
		"note --request-id discord-12 --json -- -",
		"note --request-id discord-unsent-1700000000-aB3xY9 --json -- -",
		"receipts",
		"receipts --all-handled",
		"receipts --all-replies --after 000000000004",
		"receipts --all-pending --all-handled --all-replies",
	} {
		if !allowed(strings.Fields(ok)) {
			t.Errorf("refused %q", ok)
		}
	}
	for _, bad := range []string{
		"",
		"drain --ack 1",
		"reply 1 text",
		"note --request-id other-12 --json -- -",
		"note --request-id discord-unsent-../x --json -- -",
		"note --request-id discord-12 --json -- text",
		"receipts --after",
		"receipts --after ../x",
		"receipts --unknown",
	} {
		if allowed(strings.Fields(bad)) {
			t.Errorf("allowed %q", bad)
		}
	}
}

func TestServeInstallsRefusesASecondPumpAndNoticesItsNewBuild(t *testing.T) {
	old := syncEvery
	syncEvery = 50 * time.Millisecond
	defer func() { syncEvery = old }()

	root, dir := t.TempDir(), filepath.Join(t.TempDir(), "private home's")
	p := Paths{Root: root, Home: root, Dir: dir}
	for name, body := range map[string]string{
		"bin/go-pilot/discord-pump":  "pump-1",
		"bin/go-pilot/discord-relay": "relay-1",
		"config/discord-relay.json":  "{}",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(root, "bin", "go-pilot", "discord-pump")
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { done <- Serve(ctx, p, exe, io.Discard) }()

	relay := filepath.Join(dir, "bin", "go-pilot", "discord-relay")
	waitFor := func(path, want string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			b, _ := os.ReadFile(path)
			if string(b) == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s holds %q, want %q", path, b, want)
			}
		}
	}
	waitFor(relay, "relay-1")
	if !Running(dir) {
		t.Fatal("a serving pump is not reported running")
	}
	if err := Serve(ctx, p, exe, io.Discard); err == nil {
		t.Fatal("a second pump served the same directory")
	}

	replace := func(name, body string) {
		t.Helper()
		next := filepath.Join(root, name+".next")
		if err := os.WriteFile(next, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
		past := time.Now().Add(-time.Minute)
		if err := errors.Join(os.Chtimes(next, past, past), os.Rename(next, filepath.Join(root, name))); err != nil {
			t.Fatal(err)
		}
	}
	replace("bin/go-pilot/discord-relay", "relay-2")
	waitFor(relay, "relay-2")
	replace("bin/go-pilot/discord-pump", "pump-2")
	select {
	case err := <-done:
		if !errors.Is(err, ErrReplaced) {
			t.Fatalf("serve ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pump did not notice its replaced executable")
	}
	if Running(dir) {
		t.Fatal("a stopped pump is still reported running")
	}
	if _, err := Ask(dir, []string{"receipts"}, "", time.Second); err == nil {
		t.Fatal("ask succeeded without a pump")
	}
}
