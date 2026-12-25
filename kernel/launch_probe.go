package kernel

// launch_probe.go — the kernel launch probe: built from launchprobe/launch_probe.c with
// this machine's C compiler and preloaded into the processes of a GPU unit's test.sh.
//
// 11/04: "devices opened" was the only GPU measurement, and a test that opened a device and
// then ran its checks on the CPU passed it. The probe records the kernels a process
// actually launched.

import (
	"bufio"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

//go:embed launchprobe/launch_probe.c
var launchProbeSource string

// launchProbeDir is where the built probe is kept (one file per source version).
var launchProbeDir = func() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, ".einsteinOS", "launchprobe")
}

// launchProbeCompilers are tried in order; the toolchain's clang comes last.
func launchProbeCompilers() []string {
	out := []string{"cc", "gcc", "clang"}
	for _, d := range toolchainDirs {
		out = append(out, filepath.Join(d, "clang"))
	}
	return out
}

var launchProbeMu sync.Mutex

// launchProbeLib returns the path of the built probe, building it on first use.
func launchProbeLib() (string, error) {
	launchProbeMu.Lock()
	defer launchProbeMu.Unlock()
	sum := sha256.Sum256([]byte(launchProbeSource))
	dir := launchProbeDir()
	lib := filepath.Join(dir, "launch_probe_"+hex.EncodeToString(sum[:6])+".so")
	if st, err := os.Stat(lib); err == nil && st.Size() > 0 {
		return lib, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	src := filepath.Join(dir, "launch_probe.c")
	if err := os.WriteFile(src, []byte(launchProbeSource), 0o644); err != nil {
		return "", err
	}
	var errs []string
	for _, cc := range launchProbeCompilers() {
		path, err := exec.LookPath(cc)
		if err != nil {
			continue
		}
		tmp := lib + ".tmp"
		out, err := exec.Command(path, "-shared", "-fPIC", "-O2", "-o", tmp, src, "-ldl", "-lpthread").CombinedOutput()
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v: %s", path, err, strings.TrimSpace(string(out))))
			continue
		}
		if err := os.Rename(tmp, lib); err != nil {
			return "", err
		}
		return lib, nil
	}
	if len(errs) == 0 {
		return "", fmt.Errorf("no C compiler found (tried %s)", strings.Join(launchProbeCompilers(), ", "))
	}
	return "", fmt.Errorf("the launch probe did not build: %s", strings.Join(errs, "; "))
}

// probeLaunch is one "launch" line of the probe's log.
type probeLaunch struct {
	PID    int
	API    string
	Addr   uint64
	Base   uint64
	Object string
	Symbol string // from dladdr, "" when it had none
}

// probeLog is the probe's log, read back.
type probeLog struct {
	Loaded   map[int]string // pid → executable the probe was loaded into
	Launches []probeLaunch
	Devices  []string // device nodes processes held open right after a launch returned
	// Out: the "prompt:" and "generated:" lines each process wrote to its stdout or stderr;
	// OutAt: when it wrote each (CLOCK_MONOTONIC nanoseconds, the probe's "at" line before it),
	// index for index with Out, 0 for a line no "at" line came before
	Out   map[int][]string
	OutAt map[int][]int64
	// OutLaunched: how many kernel launches the process had made when it wrote each (the "at"
	// line's third field), index for index with Out, -1 for a line whose "at" line had none
	OutLaunched map[int][]int64
	// Code: the code files (.py, .pyc, shared objects) each process opened to read
	Code map[int][]string
	// Read, Wrote, Listed: with EINSTEINOS_PROBE_FILES=1, the files the processes opened to
	// read and to write and the directories they listed (verify_build_memo.go)
	Read, Wrote, Listed map[string]bool
	// ReadBy, WroteBy: the same reads and writes by process — which process read a source and
	// which wrote the object compiled from it (link_inputs.go)
	ReadBy  map[string][]int
	WroteBy map[int][]string
}

// readProbeLog parses the probe's log file; a missing file is an empty log.
func readProbeLog(path string) probeLog {
	pl := probeLog{Loaded: map[int]string{}, Out: map[int][]string{}, OutAt: map[int][]int64{}, OutLaunched: map[int][]int64{}, Code: map[int][]string{}, Read: map[string]bool{}, Wrote: map[string]bool{}, Listed: map[string]bool{}, ReadBy: map[string][]int{}, WroteBy: map[int][]string{}}
	f, err := os.Open(path)
	if err != nil {
		return pl
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	at := map[int]int64{}       // pid → the time of the "at" line just before its next "out" line
	launched := map[int]int64{} // pid → the launches that "at" line counted
	for sc.Scan() {
		if o := strings.Split(sc.Text(), "\t"); (len(o) == 3 || len(o) == 4) && o[0] == "at" {
			pid, err1 := strconv.Atoi(o[1])
			ns, err2 := strconv.ParseInt(o[2], 10, 64)
			if err1 == nil && err2 == nil {
				at[pid] = ns
				delete(launched, pid)
				if len(o) == 4 {
					if n, err := strconv.ParseInt(o[3], 10, 64); err == nil {
						launched[pid] = n
					}
				}
			}
			continue
		}
		if o := strings.SplitN(sc.Text(), "\t", 3); len(o) == 3 && (o[0] == "rd" || o[0] == "wr" || o[0] == "dir") {
			p := filepath.Clean(o[2])
			pid, _ := strconv.Atoi(o[1])
			switch o[0] {
			case "rd":
				pl.Read[p] = true
				if pl.ReadBy[p] == nil || pl.ReadBy[p][len(pl.ReadBy[p])-1] != pid {
					pl.ReadBy[p] = append(pl.ReadBy[p], pid)
				}
			case "wr":
				pl.Wrote[p] = true
				pl.WroteBy[pid] = append(pl.WroteBy[pid], p)
			default:
				pl.Listed[p] = true
			}
			continue
		}
		if o := strings.SplitN(sc.Text(), "\t", 3); len(o) == 3 && (o[0] == "out" || o[0] == "code") {
			if pid, err := strconv.Atoi(o[1]); err == nil {
				if o[0] == "out" {
					pl.Out[pid] = append(pl.Out[pid], o[2])
					pl.OutAt[pid] = append(pl.OutAt[pid], at[pid])
					n, ok := launched[pid]
					if !ok {
						n = -1
					}
					pl.OutLaunched[pid] = append(pl.OutLaunched[pid], n)
					delete(at, pid)
					delete(launched, pid)
				} else {
					pl.Code[pid] = append(pl.Code[pid], o[2])
				}
			}
			continue
		}
		parts := strings.Split(sc.Text(), "\t")
		switch {
		case len(parts) == 3 && parts[0] == "load":
			if pid, err := strconv.Atoi(parts[1]); err == nil {
				pl.Loaded[pid] = parts[2]
			}
		case len(parts) == 3 && parts[0] == "device":
			pl.Devices = append(pl.Devices, parts[2])
		case len(parts) == 7 && parts[0] == "launch":
			pid, err1 := strconv.Atoi(parts[1])
			addr, err2 := strconv.ParseUint(parts[3], 0, 64)
			base, err3 := strconv.ParseUint(parts[4], 0, 64)
			if err1 != nil || err2 != nil || err3 != nil {
				continue
			}
			sym := parts[6]
			if sym == "-" {
				sym = ""
			}
			pl.Launches = append(pl.Launches, probeLaunch{PID: pid, API: parts[2], Addr: addr, Base: base, Object: parts[5], Symbol: sym})
		}
	}
	return pl
}

// launchProbeEnv is the shell prelude that preloads the probe and names its log.
func launchProbeEnv(lib, logPath string) string {
	return fmt.Sprintf("export EINSTEINOS_LAUNCH_LOG=%s LD_PRELOAD=%s${LD_PRELOAD:+:$LD_PRELOAD}; ", shq(logPath), shq(lib))
}

// probeLoadedExes: the distinct executables the probe was loaded into, sorted.
func probeLoadedExes(pl probeLog) []string {
	seen := map[string]bool{}
	var out []string
	for _, exe := range pl.Loaded {
		if !seen[exe] {
			seen[exe] = true
			out = append(out, exe)
		}
	}
	sort.Strings(out)
	return out
}

// probeGPUDevices adds to devices the GPU device nodes the launching processes reported
// holding (probe_devices in launch_probe.c), sorted and without repeats: a process that
// launched a kernel says which device it held, where sampling /proc every 50 ms can miss it.
func probeGPUDevices(devices []string, pl probeLog) []string {
	re := gpuDeviceRe()
	seen := map[string]bool{}
	var out []string
	for _, d := range append(append([]string{}, devices...), pl.Devices...) {
		if re.MatchString(d) && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}
