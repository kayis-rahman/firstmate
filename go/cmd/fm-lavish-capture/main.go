package main

import (
	"cmp"
	"os"

	"github.com/firstmate/firstmate/internal/lavishcapture"
	"github.com/firstmate/firstmate/internal/pathx"
)

func main() {
	home := cmp.Or(os.Getenv("FM_HOME"), pathx.CodeRoot())
	os.Exit(lavishcapture.Run(os.Args[1:], home, os.Stdout, os.Stderr))
}
