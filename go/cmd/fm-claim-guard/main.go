// Command fm-claim-guard backs the live-proof and screenshot guards; see
// bin/fm-claim-guard.sh for usage.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/firstmate/firstmate/internal/claimguard"
	"github.com/firstmate/firstmate/internal/pathx"
)

const usage = `Usage:
  fm-claim-guard.sh proof <pr-url>...
  fm-claim-guard.sh reviewed <pr-url> --head <sha>
  fm-claim-guard.sh not-visual <pr-url> --head <sha> <reason>
  fm-claim-guard.sh stop-hook

proof      reads each GitHub pull request live and prints state, mergeability,
           head, checks, screenshot verdict, the recording task's current state
           and reviewer quota. It changes nothing on the forge. Its receipt in
           state/claim-guard/ lets a message about that PR stand for
           FM_CLAIM_GUARD_MAX_AGE_MIN minutes (default 10); a merged or closed
           reading does not age. Exit 1 when a PR could not be read.
reviewed   records that the screenshots in the PR body were looked at for this
           head. The body needs images and a screenshot line naming the head.
not-visual records why this head changes nothing a user sees.
stop-hook  Claude Stop hook: blocks a final message that names a PR with no
           fresh proof, or offers a merge of a visual PR without reviewed
           screenshots at its head.
`

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout)) }

func env() claimguard.Env {
	root := os.Getenv("FM_ROOT_OVERRIDE")
	if root == "" {
		root = pathx.CodeRoot()
	}
	home := os.Getenv("FM_HOME")
	if home == "" {
		home = root
	}
	state := os.Getenv("FM_STATE_OVERRIDE")
	if state == "" {
		state = filepath.Join(home, "state")
	}
	min := 10
	if n, err := strconv.Atoi(os.Getenv("FM_CLAIM_GUARD_MAX_AGE_MIN")); err == nil && n > 0 {
		min = n
	}
	return claimguard.Env{Root: root, Home: home, State: state, MaxAge: time.Duration(min) * time.Minute, Now: time.Now}
}

func fail(code int, err any) int {
	fmt.Fprintf(os.Stderr, "fm-claim-guard: %v\n", err)
	return code
}

func run(args []string, stdin io.Reader, stdout io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, usage)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	cmd, rest := args[0], args[1:]
	switch {
	case cmd == "proof" && len(rest) > 0:
		ok, err := env().Proof(stdout, rest)
		if err != nil {
			return fail(2, err)
		}
		if !ok {
			return 1
		}
		return 0
	case cmd == "reviewed" && len(rest) == 3 && rest[1] == "--head":
		if err := env().Reviewed(rest[0], rest[2], ""); err != nil {
			return fail(1, err)
		}
		fmt.Fprintln(stdout, "recorded: screenshots reviewed; run proof again before offering the merge")
		return 0
	case cmd == "not-visual" && len(rest) == 4 && rest[1] == "--head" && rest[3] != "":
		if err := env().Reviewed(rest[0], rest[2], rest[3]); err != nil {
			return fail(1, err)
		}
		fmt.Fprintln(stdout, "recorded: no screenshots needed at this head")
		return 0
	case cmd == "stop-hook" && len(rest) == 0:
		// An unreadable payload, or one without the message, never holds a Stop.
		var p struct {
			Message string `json:"last_assistant_message"`
		}
		if json.NewDecoder(stdin).Decode(&p) != nil {
			return 0
		}
		if reason := env().StopReason(p.Message); reason != "" {
			_ = json.NewEncoder(stdout).Encode(map[string]string{"decision": "block", "reason": reason})
		}
		return 0
	}
	return fail(2, "bad arguments\n"+usage)
}
