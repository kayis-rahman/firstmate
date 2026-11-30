package discordpump

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/firstmate/firstmate/internal/envx"
)

// Command is the process a launcher replaces itself with.
type Command struct {
	Path string
	Args []string
	Env  []string
}

// local names a file in the user's private Discord directory.
func local(user string, elem ...string) string {
	return filepath.Join(append([]string{user, ".firstmate-discord"}, elem...)...)
}

// without returns env minus the named variables.
func without(env []string, names ...string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return slices.Contains(names, name)
	})
}

// RelayCommand runs the text relay installed in dir. It reads the bot token
// from the user's discord-bot.env and puts it only in the relay's environment.
func RelayCommand(user, dir string, env []string) (Command, error) {
	file := local(user, "discord-bot.env")
	token, err := envx.Get("DISCORD_BOT_TOKEN", file)
	if err != nil {
		return Command{}, fmt.Errorf("read %s: %w", file, err)
	}
	if token == "" {
		return Command{}, fmt.Errorf("no DISCORD_BOT_TOKEN in %s", file)
	}
	relay := filepath.Join(dir, "bin", "go-pilot", "discord-relay")
	env = without(env, "DISCORD_BOT_TOKEN", "FM_DISCORD_RELAY_TOKEN", "FM_HOME", "FM_ROOT_OVERRIDE",
		"FM_STATE_OVERRIDE", "FM_DATA_OVERRIDE", "FM_CONFIG_OVERRIDE", "FM_WAKE_QUEUE", "FM_WAKE_QUEUE_LOCK")
	return Command{relay, []string{relay, "run"}, append(env, "FM_DISCORD_RELAY_TOKEN="+token, "FM_HOME="+dir)}, nil
}

// VoiceCommand runs the voice bridge's own entry script against dir.
func VoiceCommand(user, dir string, env []string) Command {
	script := local(user, "voice-staging", "watch-voice.sh")
	return Command{script, []string{script}, append(without(env, "FM_HOME"), "FM_HOME="+dir)}
}

// Down describes each background loop that has no process, with the launchd
// command that restarts it.
func Down(user, dir string, uid int) ([]string, error) {
	var down []string
	for _, loop := range []struct{ name, label, pattern string }{
		{"text relay", "com.firstmate.discord-go-relay",
			regexp.QuoteMeta(filepath.Join(dir, "bin", "go-pilot", "discord-relay")) + " run"},
		{"voice bridge", "com.firstmate.discord-watcher",
			regexp.QuoteMeta(local(user, "voice-staging", "voice_relay.py"))},
	} {
		err := exec.Command("pgrep", "-f", loop.pattern).Run()
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit) && exit.ExitCode() == 1:
			down = append(down, fmt.Sprintf("Discord %s is down: launchctl kickstart -k gui/%d/%s", loop.name, uid, loop.label))
		case err != nil:
			return down, fmt.Errorf("pgrep: %w", err)
		}
	}
	return down, nil
}
