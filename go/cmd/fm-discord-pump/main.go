// fm-discord-pump: runs the background Discord loops from a private home and
// carries their inbox calls into the firstmate home. See docs/discord-relay.md.
//
//	fm-discord-pump start -dir D [-home H]   ensure a detached pump (check script)
//	fm-discord-pump run   -dir D [-home H]   serve in the foreground
//	fm-discord-pump sync  -dir D [-home H]   install the private home once
//	fm-discord-pump ask D <fm-inbox args>    the private home's inbox stand-in
//	fm-discord-pump relay -dir D             become the text relay (launchd)
//	fm-discord-pump voice -dir D             become the voice bridge (launchd)
//	fm-discord-pump live  -dir D             report a loop that is down (check script)
//
// H defaults to FM_HOME, then to the code root holding this executable.
// relay, voice and live use the .firstmate-discord directory under HOME.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/firstmate/firstmate/internal/discordpump"
)

const usage = "usage: fm-discord-pump start|run|sync -dir D [-home H] | relay|voice|live -dir D | ask D <fm-inbox args>"

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	cmd := os.Args[1]
	if cmd == "ask" {
		os.Exit(ask(os.Args[2], os.Args[3:]))
	}
	if !slices.Contains([]string{"start", "run", "sync", "relay", "voice", "live"}, cmd) {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		log.Fatal(err)
	}
	p := discordpump.Paths{Root: filepath.Dir(filepath.Dir(filepath.Dir(exe)))}
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	fs.StringVar(&p.Home, "home", os.Getenv("FM_HOME"), "firstmate operational home")
	fs.StringVar(&p.Dir, "dir", "", "private home the background loops run from")
	_ = fs.Parse(os.Args[2:])
	if p.Dir == "" || fs.NArg() != 0 {
		log.Fatal(usage)
	}
	if p.Home == "" {
		p.Home = p.Root
	}
	if p.Home, err = filepath.Abs(p.Home); err != nil {
		log.Fatal(err)
	}
	if p.Dir, err = filepath.Abs(p.Dir); err != nil {
		log.Fatal(err)
	}
	switch cmd {
	case "sync":
		err = discordpump.Sync(p)
	case "start":
		err = discordpump.Start(p, exe, 10*time.Second)
	case "run":
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		err = discordpump.Serve(ctx, p, exe, os.Stderr)
		if errors.Is(err, discordpump.ErrReplaced) {
			// Same process, so the session that started the pump still owns it.
			err = syscall.Exec(exe, os.Args, os.Environ())
		}
	case "relay", "voice", "live":
		err = service(cmd, p.Dir)
	}
	if err != nil {
		log.Fatalf("fm-discord-pump %s: %v", cmd, err)
	}
}

// service launches a background loop in place of this process, or reports the
// loops that are down.
func service(cmd, dir string) error {
	user, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if cmd == "live" {
		down, err := discordpump.Down(user, dir, os.Getuid())
		for _, line := range down {
			fmt.Println(line)
		}
		return err
	}
	c := discordpump.VoiceCommand(user, dir, os.Environ())
	if cmd == "relay" {
		syscall.Umask(0o077)
		if c, err = discordpump.RelayCommand(user, dir, os.Environ()); err != nil {
			return err
		}
	}
	return fmt.Errorf("exec %s: %w", c.Path, syscall.Exec(c.Path, c.Args, c.Env))
}

func ask(dir string, args []string) int {
	var stdin []byte
	if len(args) > 0 && args[0] == "note" {
		var err error
		if stdin, err = io.ReadAll(io.LimitReader(os.Stdin, 1<<20)); err != nil {
			fmt.Fprintln(os.Stderr, "fm-discord-pump ask:", err)
			return 1
		}
	}
	res, err := discordpump.Ask(dir, args, string(stdin), 25*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fm-discord-pump ask:", err)
		return 1
	}
	if _, err := os.Stdout.Write(res.Stdout); err != nil {
		return 1
	}
	return res.Code
}
