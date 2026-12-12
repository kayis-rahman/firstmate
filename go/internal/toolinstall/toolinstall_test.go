package toolinstall

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

// The pins live in both the shell scripts and here; a change to one side only must fail.
func TestPinsMatchShellScripts(t *testing.T) {
	sum := regexp.MustCompile(`SHA256=([0-9a-f]{64})`)
	for script, assets := range map[string]map[string]asset{
		"actionlint": actionlint.archives, "shellcheck": shellcheck.archives,
		"hc": hcAssets, "herdr": herdrAssets,
	} {
		src, err := os.ReadFile("../../../bin/fm-install-" + script + ".sh")
		if err != nil {
			t.Fatal(err)
		}
		var shell, golang []string
		for _, m := range sum.FindAllStringSubmatch(string(src), -1) {
			shell = append(shell, m[1])
		}
		for _, a := range assets {
			golang = append(golang, a.sha256)
		}
		slices.Sort(shell)
		slices.Sort(golang)
		if !slices.Equal(slices.Compact(shell), slices.Compact(golang)) {
			t.Errorf("%s checksum pins differ: shell %v, go %v", script, shell, golang)
		}
		for name, v := range map[string]string{"FM_HC_PIN_VERSION": hcVersion, "FM_HERDR_CI_VERSION": herdrVersion} {
			m := regexp.MustCompile(name + `=([0-9.]+)`).FindSubmatch(src)
			if m != nil && string(m[1]) != v {
				t.Errorf("%s = %s in shell, %s in Go", name, m[1], v)
			}
		}
	}
}
