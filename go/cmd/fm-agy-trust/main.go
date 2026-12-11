package main

import (
	"os"

	"github.com/firstmate/firstmate/internal/agytrust"
)

func main() {
	os.Exit(agytrust.Run(os.Args[1:], os.Getenv("HOME"), os.Stdout, os.Stderr))
}
