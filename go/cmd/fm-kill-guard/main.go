// fm-kill-guard is the PreToolUse hook behind bin/fm-kill-guard.sh.
//
//	<PreToolUse JSON on stdin> | fm-kill-guard
//
// It reads a Claude Code style payload (tool_input.command, or toolInput.command),
// and denies a Bash command that kills processes by name or pattern: exit 2 with
// the rule and the exact-PID alternative on stderr. Anything else, including a
// non-Bash tool, empty or malformed input, exits 0 with no output, so a broken
// payload never blocks a command. The decision lives in internal/killguard.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/firstmate/firstmate/internal/killguard"
)

type payload struct {
	ToolName  string `json:"tool_name"`
	Cwd       string `json:"cwd"`
	ToolInput struct {
		Command string `json:"command"`
	} `json:"tool_input"`
	ToolInputAlt struct {
		Command string `json:"command"`
	} `json:"toolInput"`
}

func main() {
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		return
	}
	var p payload
	if json.Unmarshal(b, &p) != nil {
		return
	}
	if p.ToolName != "" && p.ToolName != "Bash" {
		return
	}
	cmd := p.ToolInput.Command
	if cmd == "" {
		cmd = p.ToolInputAlt.Command
	}
	if cmd != "" && killguard.Check(cmd, p.Cwd) {
		fmt.Fprintln(os.Stderr, killguard.Reason)
		os.Exit(2)
	}
}
