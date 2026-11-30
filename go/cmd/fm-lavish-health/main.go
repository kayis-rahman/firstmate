package main

import (
	"cmp"
	"os"
	"time"

	"github.com/firstmate/firstmate/internal/lavishhealth"
)

func main() {
	port := cmp.Or(os.Getenv("LAVISH_AXI_PORT"), "4387")
	stateDir := cmp.Or(os.Getenv("LAVISH_AXI_STATE_DIR"), os.Getenv("HOME")+"/.lavish-axi")
	log := cmp.Or(os.Getenv("LAVISH_AXI_LOG"), stateDir+"/server.log")
	os.Exit(lavishhealth.Run(port, log, time.Now(), os.Stdout, os.Stderr))
}
