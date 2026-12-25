package kernel

// gpu_mutation.go — whether a unit's test checks what its kernels compute.
//
// The launch probe proves a kernel ran on the device, not that it computed anything. 11/13
// unit u7663fc74b8's tests/u7663fc74b8/test_gpu.cu gave router_top10 four logits, asked
// for the top two and returned 0 whenever the launch returned cudaSuccess: the indices and
// weights (1 and 3) were never read, and gpu_kernel_not_launched passed on it. The kernel
// now builds the unit once more with each launched kernel's body skipped (it returns at
// once) and runs test.sh again: a test that still exits 0 does not check that kernel.

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// kernelSkipStmt is what each skipped kernel body starts with.
const kernelSkipStmt = " return; /* einsteinOS: body skipped to see whether the test checks it */ "

var globalRe = regexp.MustCompile(`__global__\b`)

// skipKernelBodies returns src with every definition of the __global__ kernel name
// returning at its first statement, and how many definitions were changed. Declarations
// (no body) are left as they are.
func skipKernelBodies(src, name string) (string, int) {
	nameRe := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*\(`)
	var b strings.Builder
	last, n := 0, 0
	for _, g := range globalRe.FindAllStringIndex(src, -1) {
		if g[0] < last {
			continue
		}
		// the kernel's name before the end of the declarator (the next ';' or '{')
		head := src[g[1]:]
		stop := strings.IndexAny(head, ";{")
		if stop < 0 {
			break
		}
		m := nameRe.FindStringIndex(head[:stop])
		if m == nil {
			continue
		}
		// the parameter list, balanced (default arguments may hold parentheses)
		open := g[1] + m[1] - 1
		depth, i := 0, open
		for ; i < len(src); i++ {
			if src[i] == '(' {
				depth++
			} else if src[i] == ')' {
				depth--
				if depth == 0 {
					break
				}
			}
		}
		if i >= len(src) {
			break
		}
		rest := src[i+1:]
		body := strings.IndexAny(rest, ";{")
		if body < 0 || rest[body] != '{' {
			continue // a declaration
		}
		at := i + 1 + body + 1
		b.WriteString(src[last:at])
		b.WriteString(kernelSkipStmt)
		last = at
		n++
	}
	b.WriteString(src[last:])
	return b.String(), n
}

// mutationMaxKernels: at most this many kernels are rebuilt skipped, one build and test each.
const mutationMaxKernels = 6

// kernelFiles: for each kernel the unit ports and its test launched, the files of the
// workspace that define it (its port map lines and the unit's changed CUDA files).
func kernelFiles(ws, unitID string, own map[string]bool, perFile map[string][]string, launched map[string]bool) map[string][]string {
	out := map[string][]string{}
	add := func(k, f string) {
		for _, x := range out[k] {
			if x == f {
				return
			}
		}
		out[k] = append(out[k], f)
	}
	lines, _ := readPortLines(ws, unitID)
	for _, e := range lines {
		if k := symbolBase(e.name); own[k] && launched[k] {
			add(k, e.file)
		}
	}
	for f, ks := range perFile {
		for _, k := range ks {
			if own[k] && launched[k] && !isTestPath(f) {
				add(k, f)
			}
		}
	}
	// every other CUDA file of the workspace that defines the kernel: the copy build.sh links may
	// be none of the port map's or the changed files' — 12/14 00:48, 01:56 and 03:04 u2726a197a5's
	// test was said to exit 0 with the bodies of beta_sigmoid, out_norm and l2_norm skipped in
	// turn, the test unchanged since 12/14 16:28; l2_norm is defined in both
	// src/kernels/cuda/ilu_native_gdn_pre.cu, which its build.sh compiles, and
	// src/kernels/gpu/gdn_native_pre.cu, and with the body skipped in the first the test failed
	// three times of three ("l2_norm rel=79.2 … l2 mismatch")
	for f, ks := range workspaceKernelFiles(ws) {
		if isTestPath(f) {
			continue
		}
		for _, k := range ks {
			if own[k] && launched[k] {
				add(k, f)
			}
		}
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out
}

// workspaceKernelFiles: each CUDA file of ws (not under .git or a build directory), relative, with
// the kernels it defines.
func workspaceKernelFiles(ws string) map[string][]string {
	out := map[string][]string{}
	_ = filepath.WalkDir(ws, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "build", "_build", "cmake-build", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(p); ext != ".cu" && ext != ".cuh" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if ks := kernelNamesIn(string(b)); len(ks) > 0 {
			rel, _ := filepath.Rel(ws, p)
			out[filepath.ToSlash(rel)] = ks
		}
		return nil
	})
	return out
}

// resultUnchecked builds and tests a copy of the workspace once per kernel with that kernel's
// body skipped. unchecked: the kernels whose test still exited 0; inconclusive: those the
// copy could not be made, changed or built for (said, not failed).
//
// The copies are built at the same time, at most mutationBuildParallel at once, and tested
// one after another: a test is never run beside another (the GPUs are shared, and a test that
// fails for that would read as checking its kernel). A build that fails among others is built
// again alone before its kernel is called inconclusive. 11/14 unit u41a85163f4's six copies
// were built and tested in turn, each build.sh about 6.5 minutes: every verification that
// reached this gate took 1h0m28s, four of them that day; uaa158d17c5's two took 26m.
func resultUnchecked(ws, build, test, env string, files map[string][]string, buildTimeout, testTimeout time.Duration) (unchecked, inconclusive []string) {
	unchecked, inconclusive, _ = resultUncheckedTimed(ws, build, test, env, files, buildTimeout, testTimeout)
	return unchecked, inconclusive
}

// mutationTimes: what the check of a unit's kernels took — the copies, how many were built at
// once, the time their builds took and the time their tests took.
type mutationTimes struct {
	copies, parallel int
	build, test      time.Duration
}

// resultUncheckedTimed is resultUnchecked with what it took.
func resultUncheckedTimed(ws, build, test, env string, files map[string][]string, buildTimeout, testTimeout time.Duration) (unchecked, inconclusive []string, mt mutationTimes) {
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	if len(names) > mutationMaxKernels {
		names = names[:mutationMaxKernels]
	}
	type mutant struct {
		dir, why string // why: set when the copy cannot be tested
	}
	muts := make([]mutant, len(names))
	defer func() {
		for _, m := range muts {
			if m.dir != "" {
				os.RemoveAll(m.dir)
			}
		}
	}()
	buildOuts := make(map[string]string)
	var buildMu sync.Mutex
	buildOne := func(dir string) error {
		code, out, err := devVerifyRunner(env+copyTmpEnv(dir)+"bash "+build+" 2>&1", dir, buildTimeout)
		buildMu.Lock()
		buildOuts[dir] = out
		buildMu.Unlock()
		if err == nil && code != 0 {
			err = fmt.Errorf("build.sh exited %d with the body skipped", code)
		}
		return err
	}
	// make every copy
	for i, k := range names {
		dir, err := os.MkdirTemp("", "einsteinos_mutant_")
		if err != nil {
			muts[i].why = err.Error()
			continue
		}
		muts[i].dir = dir
		if err := copyTree(ws, dir); err != nil {
			muts[i].why = err.Error()
			continue
		}
		changed := 0
		for _, f := range files[k] {
			p := filepath.Join(dir, filepath.FromSlash(f))
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			src, n := skipKernelBodies(string(b), k)
			if n > 0 && os.WriteFile(p, []byte(src), 0o644) == nil {
				changed += n
			}
		}
		if changed == 0 {
			muts[i].why = "no body found to skip"
		}
	}
	// build them at the same time
	bstart := time.Now()
	mt.copies, mt.parallel = len(names), mutationBuildParallel(len(names))
	var wg sync.WaitGroup
	slots := make(chan struct{}, mt.parallel)
	failed := make([]bool, len(names))
	for i := range muts {
		if muts[i].why != "" {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			failed[i] = buildOne(muts[i].dir) != nil
		}(i)
	}
	wg.Wait()
	mt.build = time.Since(bstart)
	// a build that failed among others is built again alone, then each copy is tested in turn
	for i, k := range names {
		if muts[i].why == "" && failed[i] {
			// why it failed beside the others: 12/15 06:12 to 06:31 u61716a9a8a's copies were
			// tested 6.5 minutes apart, one rebuilt alone after another, and 05:03 to 05:36
			// u2726a197a5's six, nothing saying why their builds beside each other had failed
			log.Printf(mutationBuildFailedLogFmt, k, muts[i].dir, mutationTail(buildOuts[muts[i].dir]))
			rb := time.Now()
			if err := buildOne(muts[i].dir); err != nil {
				muts[i].why = err.Error()
			}
			mt.build += time.Since(rb)
		}
		if muts[i].why != "" {
			inconclusive = append(inconclusive, k+" ("+muts[i].why+")")
			continue
		}
		var code int
		var out string
		var err error
		ts := time.Now()
		onGPUs(func() {
			code, out, err = devVerifyRunner(env+copyTmpEnv(muts[i].dir)+"bash "+test+" 2>&1", muts[i].dir, testTimeout)
		})
		took := time.Since(ts)
		mt.test += took
		// what the copy's test did is said: 12/15 00:48, 01:56 and 03:04 u2726a197a5's copies were
		// tested "one after another in 1s", one of six said to exit 0 each time, a different one,
		// and by hand the copy with l2_norm's body skipped failed its test.sh three times of three
		// ("U272 UNIT TESTS FAILED (38)", exit 1) — nothing of the copies' runs was kept
		log.Printf(mutationTestLogFmt, k, muts[i].dir, code, err, took.Round(time.Millisecond), mutationTail(out))
		if err == nil && code == 0 {
			// once more: a copy said to pass on one run is unchecked when it passes again, and
			// inconclusive when the second run fails
			ts = time.Now()
			var code2 int
			var out2 string
			var err2 error
			onGPUs(func() {
				code2, out2, err2 = devVerifyRunner(env+copyTmpEnv(muts[i].dir)+"bash "+test+" 2>&1", muts[i].dir, testTimeout)
			})
			mt.test += time.Since(ts)
			log.Printf(mutationTestLogFmt, k, muts[i].dir, code2, err2, time.Since(ts).Round(time.Millisecond), mutationTail(out2))
			if err2 != nil || code2 != 0 {
				// a test that passed once with the kernel's body skipped can pass on what the
				// kernel did not compute: unchecked, both exits said. 12/25 00:30:31
				// u3c54588b18's copy with gdn_step_kernel's body skipped ended "32 / 32 tests
				// passed" on its first run and "FAIL: gdn_step output[0]" on its second, and the
				// unit passed with the kernel called inconclusive
				unchecked = append(unchecked, fmt.Sprintf(mutationTwiceFmt, k, code2))
				continue
			}
			unchecked = append(unchecked, k)
		}
	}
	return unchecked, inconclusive, mt
}

// %[1]s the kernel, %[2]d the second run's exit
const mutationTwiceFmt = "%[1]s (its copy's test.sh exited 0, then %[2]d run again)"

// %[1]s the kernel, %[2]s the copy, %[3]s its build's last lines
const mutationBuildFailedLogFmt = "dev_verify: the copy with %[1]s's body skipped (%[2]s) failed its build beside the others — built again alone; its last lines: %[3]s"

// %[1]s the kernel, %[2]s the copy, %[3]d its test's exit, %[4]v the runner's error, %[5]s how long,
// %[6]s the test's last lines
const mutationTestLogFmt = "dev_verify: the copy with %[1]s's body skipped (%[2]s): test.sh exited %[3]d (%[4]v) in %[5]s; its last lines: %[6]s"

// mutationTail: the last lines of a copy's test output, at most 4, on one line.
func mutationTail(out string) string {
	ls := strings.Split(strings.TrimSpace(out), "\n")
	if len(ls) > 4 {
		ls = ls[len(ls)-4:]
	}
	for i := range ls {
		if len(ls[i]) > 160 {
			ls[i] = ls[i][:160]
		}
	}
	if len(ls) == 1 && ls[0] == "" {
		return "(none)"
	}
	return strings.Join(ls, " | ")
}

// %[1]s the unit, %[2]s test.sh, %[3]d copies, %[4]d built at once, %[5]s their builds, %[6]s their tests
const mutationTimesFmt = "dev_verify: unit %[1]s: %[2]s ran again on %[3]d copies, each with one kernel's body skipped — built %[4]d at a time in %[5]s, tested one after another in %[6]s"

// mutationCPUs: this machine's CPUs (a variable for tests)
var mutationCPUs = runtime.NumCPU

// mutationBuildParallel: how many copies are built at once — one per 8 of this machine's
// CPUs, at least one, at most n.
func mutationBuildParallel(n int) int {
	p := mutationCPUs() / 8
	if p < 1 {
		p = 1
	}
	if p > n {
		p = n
	}
	if p < 1 {
		p = 1
	}
	return p
}

// copyTmpEnv: a TMPDIR of the copy's own, set after the unit's — the copies built at the same time
// shared the unit's TMPDIR (unitTmpEnv), and what a script keeps under it at a fixed name is one
// copy's or another's. 12/15 05:03 to 05:36 and 06:12 to 06:31 builds of u2726a197a5's and
// u61716a9a8a's copies failed beside each other and built alone; 00:48, 01:56 and 03:04 one of
// u2726a197a5's copies, a different one each time, was said to pass its test with a kernel's body
// skipped, and by hand that copy failed it three runs of three.
func copyTmpEnv(dir string) string {
	d := filepath.Join(dir, ".einsteinos_tmp")
	if err := os.MkdirAll(d, 0o755); err != nil {
		return ""
	}
	return fmt.Sprintf("export TMPDIR=%q; ", d)
}

// %[1]s the unit, %[2]d paths, %[3]s some of them
const mutationOneAtATimeFmt = "dev_verify: unit %[1]s: its build wrote %[2]d file(s) outside the workspace and its TMPDIR (%[3]s) — its copies are built one at a time, each tested as soon as it is built"

// outsideWrites: the files the build wrote (pl) outside the workspace and the unit's TMPDIR, /dev and
// /proc aside. 12/15 16:37:59 and 16:41:31 copies of p7a60e039c0 failed their builds beside each
// other at /tmp/baloon_unit_p150f_build/hdr_check.cpp — a path p150f8257d5's build.sh, which its
// build runs, writes whatever TMPDIR is — and were built again alone; that build also links its
// tests there (/tmp/baloon_unit_p150f_build/test_k54_rt_port).
func outsideWrites(ws, unitID string, pl probeLog) []string {
	tmp := unitTmpDir(unitID)
	var out []string
	for p := range pl.Wrote {
		c := filepath.Clean(p)
		if _, in := inWS(ws, c); in {
			continue
		}
		if tmp != "" && (c == tmp || strings.HasPrefix(c, tmp+string(filepath.Separator))) {
			continue
		}
		if strings.HasPrefix(c, "/dev/") || strings.HasPrefix(c, "/proc/") {
			continue
		}
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// resultUncheckedOneAtATime: resultUncheckedTimed for each kernel alone, one after another — each
// copy built and tested before the next is built, so what a copy wrote outside itself is its own
// when its test runs.
func resultUncheckedOneAtATime(ws, build, test, env string, files map[string][]string, buildTimeout, testTimeout time.Duration) (unchecked, inconclusive []string, mt mutationTimes) {
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	// the same kernels resultUncheckedTimed takes, at most mutationMaxKernels: 12/15 from 17:37:15
	// p7a60e039c0's copies were built one at a time, a seventh (doorbell_publish_kernel) at 17:58:27
	// and on, each kernel given to resultUncheckedTimed alone and its limit taken one by one
	if len(names) > mutationMaxKernels {
		names = names[:mutationMaxKernels]
	}
	for _, k := range names {
		u, inc, t := resultUncheckedTimed(ws, build, test, env, map[string][]string{k: files[k]}, buildTimeout, testTimeout)
		unchecked = append(unchecked, u...)
		inconclusive = append(inconclusive, inc...)
		mt.copies += t.copies
		mt.build += t.build
		mt.test += t.test
	}
	mt.parallel = 1
	return unchecked, inconclusive, mt
}
