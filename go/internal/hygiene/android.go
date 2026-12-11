package hygiene

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---- Android build leftovers: idle Gradle and Kotlin daemons, old Gradle build caches ----

const (
	gradleDaemonClass = "org.gradle.launcher.daemon.bootstrap.GradleDaemon"
	kotlinDaemonClass = "org.jetbrains.kotlin.daemon.KotlinCompileDaemon"
	// gradleCacheDays is how long a Gradle cache entry may sit unchanged before
	// the sweep removes it, and gradleCacheDeepDays the same under deep pressure.
	gradleCacheDays     = 30
	gradleCacheDeepDays = 7
	// daemonIdleWindow is how long a daemon's CPU time must have stood still,
	// across sweeps, before it counts as idle.
	daemonIdleWindow = 30 * time.Minute
	daemonIdleFile   = "hygiene-daemon-idle.json"
)

// gradleProcs sorts the Gradle-related processes of a process table.
type gradleProcs struct {
	clients []psProc // wrapper and launcher processes: a build is running
	ides    []psProc // Android Studio, IntelliJ and other tooling-API clients: a build may run with no client process
	daemons []psProc
	kotlin  []psProc
}

// ClassifyGradle finds the live Gradle build clients, Gradle daemons, and Kotlin
// compile daemons.
func ClassifyGradle(procs []psProc) (g gradleProcs) {
	for _, p := range procs {
		switch {
		case strings.Contains(p.cmd, gradleDaemonClass):
			g.daemons = append(g.daemons, p)
		case strings.Contains(p.cmd, kotlinDaemonClass):
			g.kotlin = append(g.kotlin, p)
		case isIDEClient(p.cmd):
			g.ides = append(g.ides, p)
		case strings.Contains(p.cmd, "org.gradle.wrapper.GradleWrapperMain"),
			strings.Contains(p.cmd, "org.gradle.launcher.GradleMain"),
			exeBase(p.cmd) == "gradle", exeBase(p.cmd) == "gradlew":
			g.clients = append(g.clients, p)
		}
	}
	return g
}

// GradleDaemonVersion is the Gradle version a daemon runs: the argument after
// its class name.
func GradleDaemonVersion(cmd string) string {
	_, rest, ok := strings.Cut(cmd, gradleDaemonClass)
	if f := strings.Fields(rest); ok && len(f) > 0 {
		return f[0]
	}
	return ""
}

var ideMarkers = []string{"Android Studio", "IntelliJ", "/Contents/MacOS/studio", "/Contents/MacOS/idea", "vscode-gradle", "redhat.java", "buildship"}

// isIDEClient reports an IDE or editor plugin that drives Gradle through the
// tooling API, so a build can run with no gradle client process.
func isIDEClient(cmd string) bool {
	for _, m := range ideMarkers {
		if strings.Contains(cmd, m) {
			return true
		}
	}
	return false
}

type cpuReading struct {
	At  int64  `json:"at"`
	CPU string `json:"cpu"`
}

type idleMark struct {
	PID      int          `json:"pid"`
	Start    int64        `json:"start"`
	Readings []cpuReading `json:"readings"`
}

const (
	readingKeep    = 2 * time.Hour
	readingSpacing = time.Minute
)

// parseCPU reads ps's cumulative CPU time: [[dd-]hh:]mm:ss[.cc].
func parseCPU(s string) (time.Duration, bool) {
	whole, frac, _ := strings.Cut(s, ".")
	d, ok := parseEtime(whole)
	if !ok {
		return 0, false
	}
	if frac != "" {
		n, err := strconv.Atoi(frac)
		if err != nil || n < 0 {
			return 0, false
		}
		d += time.Duration(n) * time.Second / time.Duration(math.Pow10(len(frac)))
	}
	return d, true
}

// DaemonIdleFor says how long each process has been idle, from the timestamped
// CPU readings of earlier sweeps (prev) and this one. A process is matched by pid
// and start time. It is idle when the most recent reading at least 30 minutes old
// shows CPU growth under 1 percent of the time since (background GC and JIT
// noise); the idle time is then the age of that reading. With no reading that old,
// more growth, or a reading older than an hour (too stale to show recent quiet), it is not idle (0). marks is what to keep for the next sweep:
// the readings of the last two hours, plus the one idleness was judged against.
func DaemonIdleFor(prev []idleMark, procs []psProc, now time.Time) (idle map[int]time.Duration, marks []idleMark) {
	idle = map[int]time.Duration{}
	for _, p := range procs {
		start := now.Add(-p.age).Unix()
		var readings []cpuReading
		for _, m := range prev {
			if d := m.Start - start; m.PID == p.pid && d >= -5 && d <= 5 {
				readings = m.Readings
				break
			}
		}
		cur, curOK := parseCPU(p.cpu)
		var base *cpuReading
		for i := range readings {
			if age := now.Sub(time.Unix(readings[i].At, 0)); age >= daemonIdleWindow && (base == nil || readings[i].At > base.At) {
				base = &readings[i]
			}
		}
		if base != nil {
			if b, ok := parseCPU(base.CPU); ok && curOK && cur >= b && now.Sub(time.Unix(base.At, 0)) <= 2*daemonIdleWindow && (cur-b)*100 < now.Sub(time.Unix(base.At, 0)) {
				idle[p.pid] = now.Sub(time.Unix(base.At, 0))
			}
		}
		var kept []cpuReading
		for i := range readings {
			if now.Sub(time.Unix(readings[i].At, 0)) <= readingKeep || (base != nil && readings[i].At == base.At) {
				kept = append(kept, readings[i])
			}
		}
		if n := len(kept); n == 0 || now.Sub(time.Unix(kept[n-1].At, 0)) >= readingSpacing {
			kept = append(kept, cpuReading{now.Unix(), p.cpu})
		}
		marks = append(marks, idleMark{p.pid, start, kept})
	}
	return idle, marks
}

// gradleStopper finds the gradle executable that stops daemons of one version:
// that version's distribution under the Gradle home, else gradle on the PATH
// when it is that version.
func gradleStopper(gradleHome, version string) string {
	for _, kind := range []string{"bin", "all"} {
		pattern := filepath.Join(gradleHome, "wrapper", "dists", "gradle-"+version+"-"+kind, "*", "gradle-"+version, "bin", "gradle")
		if m, _ := filepath.Glob(pattern); len(m) > 0 {
			sort.Strings(m)
			return m[0]
		}
	}
	if p, err := exec.LookPath("gradle"); err == nil {
		if out, err := run(2*time.Minute, "/", p, "--version"); err == nil && strings.Contains(out, "Gradle "+version+"\n") {
			return p
		}
	}
	return ""
}

func (e *env) gradleHome() string { return filepath.Join(e.userHome, ".gradle") }

// gradleReading reads the process table and returns the current Gradle
// processes with how long each daemon's CPU time has stood still, tracked across
// sweeps in the state folder.
func (e *env) gradleReading() (g gradleProcs, idle map[int]time.Duration, err error) {
	procs, err := listProcs()
	if err != nil {
		return g, nil, err
	}
	g = ClassifyGradle(procs)
	daemons := append(append([]psProc{}, g.daemons...), g.kotlin...)
	path := ""
	var prev []idleMark
	if e.state != "" {
		path = filepath.Join(e.state, daemonIdleFile)
		if b, rerr := os.ReadFile(path); rerr == nil {
			_ = json.Unmarshal(b, &prev)
		}
	}
	idle, marks := DaemonIdleFor(prev, daemons, clockNow())
	if path != "" && (len(prev) > 0 || len(marks) > 0) {
		if b, merr := json.Marshal(marks); merr == nil {
			_ = os.WriteFile(path, b, 0o644)
		}
	}
	return g, idle, nil
}

func isIdle(d time.Duration) bool { return d >= daemonIdleWindow }

func notIdleReason(d time.Duration) string {
	return fmt.Sprintf("not idle for %s yet (CPU time barely moved for %s)", daemonIdleWindow, d.Round(time.Minute))
}

// sweepGradleDaemons stops the Gradle and Kotlin daemons whose CPU time has
// barely moved (under 1 percent growth) for 30 minutes of sweeps, and only while no Gradle build client and no
// IDE is running. A Gradle
// daemon is stopped with that version's own gradle --stop, and a Kotlin daemon
// with SIGTERM; nothing is ever killed with SIGKILL, and a daemon that cannot be
// stopped cleanly stays.
func (e *env) sweepGradleDaemons() {
	g, idle, err := e.gradleReading()
	if err != nil {
		fmt.Fprintf(e.out, "skip gradle daemons: %v\n", err)
		return
	}
	if len(g.daemons)+len(g.kotlin) == 0 {
		return
	}
	if len(g.clients) > 0 {
		fmt.Fprintf(e.out, "skip gradle daemons: a gradle build is running (pid %d)\n", g.clients[0].pid)
		return
	}
	if len(g.ides) > 0 {
		fmt.Fprintf(e.out, "skip gradle daemons: an IDE may be driving them (pid %d)\n", g.ides[0].pid)
		return
	}
	stopped := map[string]bool{} // versions already stopped
	busyPID := map[string]int{}  // versions with a daemon that is not idle: gradle --stop would stop it too
	for _, p := range g.daemons {
		if v := GradleDaemonVersion(p.cmd); !isIdle(idle[p.pid]) && busyPID[v] == 0 {
			busyPID[v] = p.pid
		}
	}
	for _, p := range g.daemons {
		v := GradleDaemonVersion(p.cmd)
		label := fmt.Sprintf("gradle daemon pid=%d version=%s age=%s", p.pid, v, p.age.Round(time.Minute))
		switch {
		case !isIdle(idle[p.pid]):
			fmt.Fprintf(e.out, "skip %s: %s\n", label, notIdleReason(idle[p.pid]))
			continue
		case busyPID[v] != 0:
			fmt.Fprintf(e.out, "skip %s: gradle --stop would also stop the busy daemon pid=%d of the same version\n", label, busyPID[v])
			continue
		case !e.yes:
			fmt.Fprintf(e.out, "would stop %s [gradle --stop]\n", label)
			continue
		case stopped[v]:
			// The same --stop already asked for every daemon of this version.
		default:
			bin := gradleStopper(e.gradleHome(), v)
			if v == "" || bin == "" {
				fmt.Fprintf(e.out, "skip %s: no gradle %s distribution found to stop it cleanly\n", label, v)
				continue
			}
			if out, err := run(2*time.Minute, "/", bin, "--stop"); err != nil {
				fmt.Fprintf(e.out, "skip %s: gradle --stop failed: %s\n", label, outcome(out, err))
				continue
			}
			stopped[v] = true
		}
		if !waitGone(p.pid) {
			fmt.Fprintf(e.out, "skip %s: still running after gradle --stop\n", label)
			continue
		}
		fmt.Fprintf(e.out, "stopped %s\n", label)
	}
	for _, p := range g.kotlin {
		label := fmt.Sprintf("kotlin daemon pid=%d age=%s", p.pid, p.age.Round(time.Minute))
		switch {
		case !isIdle(idle[p.pid]):
			fmt.Fprintf(e.out, "skip %s: %s\n", label, notIdleReason(idle[p.pid]))
		case !e.yes:
			fmt.Fprintf(e.out, "would stop %s [SIGTERM]\n", label)
		case signalProc(p.pid, 15) != nil || !waitGone(p.pid):
			fmt.Fprintf(e.out, "skip %s: still running after SIGTERM\n", label)
		default:
			fmt.Fprintf(e.out, "stopped %s\n", label)
		}
	}
}

var gradleVersionDir = regexp.MustCompile(`^\d+(\.\d+)+(-[A-Za-z0-9.]+)?$`)

// gradleBusy says why Gradle's caches must stay for now: a build client or an
// IDE is running, or a daemon has not been idle for the whole window.
func (e *env) gradleBusy() string {
	g, idle, err := e.gradleReading()
	switch {
	case err != nil:
		return err.Error()
	case len(g.clients) > 0:
		return fmt.Sprintf("a gradle build is running (pid %d)", g.clients[0].pid)
	case len(g.ides) > 0:
		return fmt.Sprintf("an IDE may be running a build (pid %d)", g.ides[0].pid)
	}
	for _, p := range append(append([]psProc{}, g.daemons...), g.kotlin...) {
		if !isIdle(idle[p.pid]) {
			return fmt.Sprintf("a gradle or kotlin daemon is busy (pid %d)", p.pid)
		}
	}
	return ""
}

// gradleClientBusy is the cheap form of gradleBusy, for a recheck between removals.
func gradleClientBusy() string {
	procs, err := listProcs()
	if err != nil {
		return err.Error()
	}
	if g := ClassifyGradle(procs); len(g.clients) > 0 {
		return fmt.Sprintf("a gradle build is running (pid %d)", g.clients[0].pid)
	} else if len(g.ides) > 0 {
		return fmt.Sprintf("an IDE may be running a build (pid %d)", g.ides[0].pid)
	}
	return ""
}

// sweepGradleCaches removes old Gradle build output from the user's own Gradle
// home: build-cache files, transform and jar cache entries, and per-version
// caches, each when nothing in it changed within the age limit (shorter under
// deep pressure). Downloaded dependencies (modules-2), wrappers, and any Gradle
// home outside the user's folder are never touched, and nothing is removed
// while a Gradle build runs.
func (e *env) sweepGradleCaches() {
	caches := filepath.Join(e.gradleHome(), "caches")
	if e.userHome == "" || !exists(caches) {
		return
	}
	fmt.Fprintf(e.out, "gradle caches %s size=%s\n", caches, human(diskBytes(caches)))
	days := gradleCacheDays
	if e.level == levelDeep {
		days = gradleCacheDeepDays
	}
	cutoff := ageCutoff(days)
	archive := func(rel string) string { return filepath.Join(e.settings.ArchiveDir, "videos", "gradle", rel) }
	var units []string
	var buildCaches []string
	names := entries(caches)
	for _, name := range names {
		p := filepath.Join(caches, name)
		switch {
		case strings.HasPrefix(name, "build-cache-"):
			buildCaches = append(buildCaches, p)
		case strings.HasPrefix(name, "transforms-"), strings.HasPrefix(name, "jars-"):
			for _, sub := range entries(p) {
				units = append(units, filepath.Join(p, sub))
			}
		case gradleVersionDir.MatchString(name):
			units = append(units, p)
		}
	}
	if len(buildCaches)+len(units) == 0 {
		return
	}
	if why := e.gradleBusy(); why != "" {
		fmt.Fprintf(e.out, "skip gradle caches %s: %s\n", caches, why)
		return
	}
	for _, p := range buildCaches {
		if e.keep.Blocks(p) {
			fmt.Fprintf(e.out, "skip gradle build cache %s: kept by keep list\n", p)
			continue
		}
		e.dropOldFiles("gradle build cache", p, cutoff)
	}
	for _, p := range units {
		rel, _ := filepath.Rel(caches, p)
		switch {
		case e.keep.Blocks(p):
			fmt.Fprintf(e.out, "skip gradle cache %s: kept by keep list\n", p)
		case !oldTree(p, cutoff):
			// In use lately, or empty: it stays, and says nothing.
		default:
			// A build can start during the sweep.
			if e.yes {
				if why := gradleClientBusy(); why != "" {
					fmt.Fprintf(e.out, "skip gradle cache %s: %s\n", p, why)
					continue
				}
			}
			e.drop("gradle cache", p, archive(rel))
		}
	}
}
