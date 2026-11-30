package main

import (
	"os"

	"github.com/firstmate/firstmate/internal/pathx"
	"github.com/firstmate/firstmate/internal/projectmode"
)

func main() {
	data := os.Getenv("FM_DATA_OVERRIDE")
	if data == "" {
		home := os.Getenv("FM_HOME")
		if home == "" {
			home = os.Getenv("FM_ROOT_OVERRIDE")
		}
		if home == "" {
			home = pathx.CodeRoot()
		}
		data = home + "/data"
	}
	os.Exit(projectmode.Run(os.Args[1:], data+"/projects.md", os.Stdout, os.Stderr))
}
