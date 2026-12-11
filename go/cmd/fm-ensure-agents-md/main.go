package main

import (
	"os"

	"github.com/firstmate/firstmate/internal/ensureagents"
)

func main() {
	os.Exit(ensureagents.Run(os.Args[1:], os.Stdout, os.Stderr))
}
