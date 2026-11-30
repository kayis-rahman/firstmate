package main

import (
	"fmt"
	"os"

	"github.com/firstmate/firstmate/internal/frontdeskgate"
)

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: fm-discord-front-desk-gate.sh < trusted-parent-steer")
		os.Exit(2)
	}
	if !frontdeskgate.Delegated(os.Stdin) {
		os.Exit(1)
	}
}
