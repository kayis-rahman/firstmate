// Command fm-hygiene is the Go implementation behind bin/fm-hygiene.sh, whose
// header owns the usage, the configuration, and the removal rules.
package main

import (
	"os"

	"github.com/firstmate/firstmate/internal/hygiene"
)

func main() {
	os.Exit(hygiene.Main(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}
