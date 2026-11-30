// fm-claude-account-choice: pick the Claude account a fresh worker launches on
// under config/claude-account-policy=soonest-reset.
//
//	fm-claude-account-choice [--model <model>] -- <entry> <entry>...
//
// Each entry is a config/claude-accounts line: `ordinary` or an absolute config
// directory. One quota-axi read covers them all. The chosen entry is the only
// stdout line; the evidence for every entry goes to stderr. Exit 1 refuses
// (unreadable quota, or every account at its limit), exit 2 is usage.
// bin/fm-spawn.sh is the caller.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/firstmate/firstmate/internal/claudeaccount"
)

const readBound = 60 * time.Second

func main() {
	model := flag.String("model", "", "model the worker launches with")
	flag.Parse()
	entries := flag.Args()
	if len(entries) == 0 {
		fmt.Fprintln(os.Stderr, "usage: fm-claude-account-choice [--model <model>] -- <entry>...")
		os.Exit(2)
	}
	home := os.Getenv("HOME")
	var roots []string
	for _, entry := range entries {
		if entry == "ordinary" {
			continue
		}
		if strings.ContainsRune(entry, os.PathListSeparator) {
			refuse(fmt.Errorf("account root %s contains %q, which QUOTA_AXI_CLAUDE_PROFILES cannot list", entry, os.PathListSeparator))
		}
		roots = append(roots, entry)
	}

	ctx, cancel := context.WithTimeout(context.Background(), readBound)
	defer cancel()
	cmd := exec.CommandContext(ctx, "quota-axi", "--provider", "claude", "--full", "--json")
	cmd.WaitDelay = time.Second
	// The unset-directory profile must be the default login, which is what
	// `ordinary` launches, and nothing may replace the live reading.
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR", "QUOTA_AXI_CLAUDE_PROFILES", "QUOTA_AXI_CLAUDE_SWAP", "QUOTA_AXI_SNAPSHOT":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "QUOTA_AXI_CLAUDE_PROFILES="+strings.Join(roots, string(os.PathListSeparator)))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// A non-zero exit can still carry a snapshot naming the failed account.
	out, runErr := cmd.Output()

	chosen, report, err := claudeaccount.Choose(out, entries, home, *model)
	fmt.Fprintln(os.Stderr, "claude-account-choice: policy=soonest-reset")
	for _, line := range report {
		fmt.Fprintln(os.Stderr, "  "+line)
	}
	if err != nil {
		if runErr != nil {
			err = fmt.Errorf("%w (quota-axi: %v %s)", err, runErr, strings.TrimSpace(stderr.String()))
		}
		refuse(err)
	}
	fmt.Fprintln(os.Stderr, "  chosen="+chosen+" (soonest weekly reset with quota left)")
	fmt.Println(chosen)
}

func refuse(err error) {
	fmt.Fprintf(os.Stderr, "error: config/claude-account-policy cannot choose a Claude account: %v; no account was guessed - fix the reading, wait for a reset, or name one with --account\n", err)
	os.Exit(1)
}
