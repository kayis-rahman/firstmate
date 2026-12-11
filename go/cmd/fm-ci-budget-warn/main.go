package main

import (
	"os"

	"github.com/firstmate/firstmate/internal/cibudget"
)

func main() {
	os.Exit(cibudget.Run(os.Args[1:], os.Getenv("GITHUB_ACTIONS") == "true", os.Stdout, os.Stderr))
}
