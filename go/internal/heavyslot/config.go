package heavyslot

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Limit caps how many holders whose kind is listed may hold a slot at once,
// for kinds that compete for one exclusive resource such as a simulator.
type Limit struct {
	Name  string
	Max   int
	Kinds []string
}

// Config is the pool policy: total capacity, per-resource limits and the
// long-hold warning age. Parse reads it from config/heavy-slot.
type Config struct {
	Capacity    int
	Limits      []Limit
	WarnDefault time.Duration            // 0 turns the default warning off
	WarnByKind  map[string]time.Duration // 0 turns one kind's warning off
	MinFreeGB   int                      // disk a job must leave free; 0 turns the check off
	UseGB       map[string]int           // expected disk use by kind
	UseDefault  int                      // expected use of an unlisted kind
}

// UseFor is the disk a job of kind is expected to write; 0 means it is never
// checked (the disk cleanup runs as "hygiene" and must start on a full disk).
func (c Config) UseFor(kind string) int {
	if n, ok := c.UseGB[kind]; ok {
		return n
	}
	return c.UseDefault
}

// DefaultConfig is the policy when config/heavy-slot is absent: three heavy
// jobs in total, one iPhone simulator job and one Android emulator at a time.
func DefaultConfig() Config {
	return Config{
		Capacity: 3,
		Limits: []Limit{
			{Name: "simulator", Max: 1, Kinds: []string{"xcodebuild", "xctest", "simulator", "ios-simulator"}},
			{Name: "emulator", Max: 1, Kinds: []string{"emulator", "android-emulator"}},
		},
		WarnDefault: 45 * time.Minute,
		WarnByKind:  map[string]time.Duration{},
		MinFreeGB:   10,
		UseDefault:  2,
		UseGB: map[string]int{
			"xcodebuild": 8, "xctest": 8, "gradle": 5, "emulator": 5, "android-emulator": 5,
			"simulator": 4, "ios-simulator": 4, "remotion": 3, "hygiene": 0,
		},
	}
}

// ConfigFile is the file name under the home's config directory.
const ConfigFile = "heavy-slot"

// LoadConfig reads path on top of the defaults. An absent file keeps the
// defaults; an unreadable or malformed one is an error naming the line.
func LoadConfig(path string) (Config, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	c, err := ParseConfig(f)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// ParseConfig reads the line format documented in docs/configuration.md.
func ParseConfig(r io.Reader) (Config, error) {
	c := DefaultConfig()
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if err := c.apply(f); err != nil {
			return Config{}, fmt.Errorf("line %d: %w", n, err)
		}
	}
	return c, sc.Err()
}

func (c *Config) apply(f []string) error {
	switch f[0] {
	case "capacity":
		if len(f) != 2 {
			return fmt.Errorf("capacity needs one number")
		}
		n, err := strconv.Atoi(f[1])
		if err != nil || n < 1 {
			return fmt.Errorf("capacity %q must be a whole number of at least 1", f[1])
		}
		c.Capacity = n
	case "limit":
		if len(f) < 4 {
			return fmt.Errorf("limit needs <name> <max> <kind>...")
		}
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 1 {
			return fmt.Errorf("limit %s max %q must be a whole number of at least 1", f[1], f[2])
		}
		l := Limit{Name: f[1], Max: n, Kinds: f[3:]}
		for i := range c.Limits {
			if c.Limits[i].Name == l.Name {
				c.Limits[i] = l
				return nil
			}
		}
		c.Limits = append(c.Limits, l)
	case "warn":
		if len(f) != 2 && len(f) != 3 {
			return fmt.Errorf("warn needs [<kind>] <duration|off>")
		}
		d, err := parseWarn(f[len(f)-1])
		if err != nil {
			return err
		}
		if len(f) == 2 {
			c.WarnDefault = d
		} else {
			c.WarnByKind[f[1]] = d
		}
	case "min-free-gb":
		if len(f) != 2 {
			return fmt.Errorf("min-free-gb needs one number")
		}
		n, err := strconv.Atoi(f[1])
		if err != nil || n < 0 {
			return fmt.Errorf("min-free-gb %q must be a whole number of at least 0", f[1])
		}
		c.MinFreeGB = n
	case "use":
		if len(f) != 3 {
			return fmt.Errorf("use needs <kind> <gb>")
		}
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 0 {
			return fmt.Errorf("use %s %q must be a whole number of at least 0", f[1], f[2])
		}
		c.UseGB[f[1]] = n
	default:
		return fmt.Errorf("unknown directive %q (want capacity, limit, warn, min-free-gb or use)", f[0])
	}
	return nil
}

func parseWarn(s string) (time.Duration, error) {
	if s == "off" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("warn duration %q must be like 45m or off", s)
	}
	return d, nil
}

// WarnFor is the age after which a holder of kind counts as long-held; 0 means never.
func (c Config) WarnFor(kind string) time.Duration {
	if d, ok := c.WarnByKind[kind]; ok {
		return d
	}
	return c.WarnDefault
}

// Admissible reports whether a new holder of kind may start given the current
// holders: the total and every limit that lists kind must have room.
func (c Config) Admissible(holders []Entry, kind string) bool {
	if len(holders) >= c.Capacity {
		return false
	}
	for _, l := range c.Limits {
		if !l.has(kind) {
			continue
		}
		used := 0
		for _, h := range holders {
			if l.has(h.Kind) {
				used++
			}
		}
		if used >= l.Max {
			return false
		}
	}
	return true
}

func (l Limit) has(kind string) bool {
	for _, k := range l.Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// Used counts the holders a limit currently covers.
func (l Limit) Used(holders []Entry) int {
	n := 0
	for _, h := range holders {
		if l.has(h.Kind) {
			n++
		}
	}
	return n
}
