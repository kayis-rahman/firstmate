// Package housekeeping is the Go twin of bin/fm-housekeeping.sh, whose header
// owns the contract: a read-only inventory of cleanup candidates and an apply
// step that only acts on explicitly approved candidate ids.
package housekeeping

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

const usageText = "Usage: fm-housekeeping.sh scan [report-path] | apply <report-path> <approved-list-file> | arm\n"

// Config is what the shell script derives from its environment at the top.
type Config struct {
	ScriptDir string // directory holding fm-crew-state.sh, fm-teardown.sh, fm-check-register.sh
	Root      string // FM_ROOT_OVERRIDE, else the parent of ScriptDir
	HomeDir   string // FM_HOME, else Root
	State     string // FM_STATE_OVERRIDE, else HomeDir/state
	Home      string // HOME
	Stdout    io.Writer
	Stderr    io.Writer
}

// NewConfig reads the environment like the script's preamble.
func NewConfig(scriptDir string, stdout, stderr io.Writer) *Config {
	c := &Config{ScriptDir: scriptDir, Home: os.Getenv("HOME"), Stdout: stdout, Stderr: stderr}
	c.Root = os.Getenv("FM_ROOT_OVERRIDE")
	if c.Root == "" {
		c.Root = scriptDir + "/.."
		if abs, err := absDir(c.Root); err == nil {
			c.Root = abs
		}
	}
	c.HomeDir = os.Getenv("FM_HOME")
	if c.HomeDir == "" {
		c.HomeDir = c.Root
	}
	c.State = os.Getenv("FM_STATE_OVERRIDE")
	if c.State == "" {
		c.State = c.HomeDir + "/state"
	}
	return c
}

// homeOrHomeDir is HOME when set and non-empty, else the firstmate home.
func (c *Config) homeOrHomeDir() string {
	if c.Home != "" {
		return c.Home
	}
	return c.HomeDir
}

// Run is fm-housekeeping.sh.
func Run(args []string, c *Config) int {
	report := ""
	if len(args) > 1 {
		report = args[1]
	}
	if report == "" {
		report = c.HomeDir + "/data/housekeeping-report-" + time.Now().Format("20060102-150405") + ".tsv"
	}
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "scan":
		return c.scan(report)
	case "check":
		return c.checkWeekly()
	case "apply":
		if len(args) != 3 && len(args) != 4 {
			io.WriteString(c.Stderr, usageText)
			return 2
		}
		mode := ""
		if len(args) == 4 {
			mode = args[3]
		}
		return c.apply(args[1], args[2], mode)
	case "arm":
		if len(args) != 1 {
			io.WriteString(c.Stderr, usageText)
			return 2
		}
		return c.arm()
	case "-h", "--help":
		io.WriteString(c.Stdout, usageText)
		return 0
	}
	io.WriteString(c.Stderr, usageText)
	return 2
}

func (c *Config) arm() int {
	if err := os.MkdirAll(c.State, 0o777); err != nil {
		fmt.Fprintf(c.Stderr, "mkdir: %v\n", err)
		return 1
	}
	script := c.State + "/housekeeping-weekly.check.sh"
	body := "#!/usr/bin/env bash\nexec \"" + c.ScriptDir + "/fm-housekeeping.sh\" check\n"
	if err := os.WriteFile(script, []byte(body), 0o666); err != nil {
		fmt.Fprintf(c.Stderr, "%s: %s\n", script, errText(err))
		return 1
	}
	if err := os.Chmod(script, 0o700); err != nil {
		fmt.Fprintf(c.Stderr, "chmod: %v\n", err)
		return 1
	}
	return run(c, os.Stdin, c.ScriptDir+"/fm-check-register.sh", "housekeeping-weekly")
}

// checkWeekly scans at most once a week and records when it last did.
func (c *Config) checkWeekly() int {
	record := c.State + "/.housekeeping-last-scan"
	now := time.Now().Unix()
	previous := int64(0)
	if isFile(record) {
		if b, err := os.ReadFile(record); err == nil {
			first := string(b)
			if i := strings.IndexByte(first, '\n'); i >= 0 {
				first = first[:i]
			}
			if v := readFirstWord(first); isDigits(v) {
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					previous = n
				}
			}
		}
	}
	if now-previous < 604800 {
		return 0
	}
	if rc := c.scan(c.HomeDir + "/data/housekeeping-report-" + time.Now().Format("20060102") + ".tsv"); rc != 0 {
		return 1
	}
	if err := os.WriteFile(record, []byte(strconv.FormatInt(now, 10)+"\n"), 0o666); err != nil {
		fmt.Fprintf(c.Stderr, "%s: %s\n", record, errText(err))
		return 1
	}
	return 0
}
