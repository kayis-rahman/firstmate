package main

import (
	"cmp"
	"fmt"
	"io"
	"os"

	"github.com/firstmate/firstmate/internal/pathx"
	"github.com/firstmate/firstmate/internal/updategocheck"
)

const usageText = `fm-update-go-check.sh - inspect pulled shell changes against docs/go-port.md.

Usage:
  fm-update-go-check.sh <old-commit> <new-commit>
  fm-update-go-check.sh --help

Lists shell scripts under bin/ added or changed between <old-commit> and
<new-commit>. Any changed script that has a Go port in docs/go-port.md is
flagged as out of date and removed from $FM_HOME/config/go-pilot so it falls
back to shell until re-ported and re-verified. Newly added standalone helper
scripts are reported as port candidates. Best-effort rebuilds Go pilot tools
via bin/fm-go-pilot-build.sh. Never blocks the update (exits 0).
`

func main() {
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		io.WriteString(os.Stdout, usageText)
		return
	}
	if len(args) != 2 {
		fmt.Fprint(os.Stderr, usageText)
		os.Exit(2)
	}
	codeRoot := pathx.CodeRoot()
	root := cmp.Or(os.Getenv("FM_ROOT_OVERRIDE"), codeRoot)
	home := cmp.Or(os.Getenv("FM_HOME"), root)
	os.Exit(updategocheck.Run(updategocheck.Options{
		Root:        root,
		PilotConfig: cmp.Or(os.Getenv("FM_CONFIG_OVERRIDE"), home+"/config") + "/go-pilot",
		BuildScript: codeRoot + "/bin/fm-go-pilot-build.sh",
	}, args[0], args[1], os.Stdout))
}
