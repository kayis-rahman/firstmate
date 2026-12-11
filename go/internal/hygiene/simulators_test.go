package hygiene

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A sweep with no booted simulator and the store over budget must not run any
// simctl command, in a dry run or with --yes, whatever the config lists.
func TestSweepSimulatorsNeverRunsSimctl(t *testing.T) {
	for _, yes := range []bool{false, true} {
		e, out := testEnv(t, yes)
		stubs := t.TempDir()
		log := filepath.Join(stubs, "xcrun.log")
		body := "#!/bin/sh\necho \"$*\" >> '" + log + "'\n" +
			`if [ "$*" = "simctl list devices -j" ]; then echo '{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-27-0":[{"name":"iPhone 18 Pro","udid":"U-1","state":"Shutdown","dataPathSize":2048}]}}'; fi\n`
		put(t, filepath.Join(stubs, "xcrun"), body)
		if err := os.Chmod(filepath.Join(stubs, "xcrun"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", stubs+":"+os.Getenv("PATH"))
		store := filepath.Join(e.userHome, "Library", "Developer", "CoreSimulator")
		put(t, filepath.Join(store, "Devices", "U-1", "data"), strings.Repeat("x", 4096))
		e.settings.SimulatorBudgetGB = 0

		e.sweepSimulators()

		if !lineWith(out.String(), "(over budget)") {
			t.Fatalf("yes=%v: store not reported over budget: %s", yes, out)
		}
		if b, err := os.ReadFile(log); err == nil {
			t.Fatalf("yes=%v: xcrun was run: %s", yes, b)
		}
		if lineWith(out.String(), "erase") && !lineWith(out.String(), "never") {
			t.Fatalf("yes=%v: report offers erasing: %s", yes, out)
		}
		if e.freed != 0 {
			t.Fatalf("yes=%v: simulators counted as freed: %d", yes, e.freed)
		}
	}
}
