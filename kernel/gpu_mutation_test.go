package kernel

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAKernelsBodyIsSkippedAndItsDeclarationLeft(t *testing.T) {
	src := `__global__ void router_top10_kernel(const float* l, int n, int* idx);
template <int K>
__global__ void __launch_bounds__(512) router_top10_kernel(const float* l, int n = (1 + 2), int* idx)
{
    idx[0] = 1;
}
__global__ void other_kernel(int* p) { p[0] = 2; }
`
	got, n := skipKernelBodies(src, "router_top10_kernel")
	if n != 1 || !strings.Contains(got, "int* idx)\n{"+kernelSkipStmt+"\n    idx[0] = 1;") {
		t.Fatalf("%d\n%s", n, got)
	}
	if !strings.Contains(got, "int n, int* idx);") || !strings.Contains(got, "other_kernel(int* p) { p[0] = 2; }") {
		t.Fatalf("declaration or another kernel changed:\n%s", got)
	}
	if _, n := skipKernelBodies(src, "missing_kernel"); n != 0 {
		t.Fatal(n)
	}
}

// 11/13 unit u7663fc74b8's test returned 0 on cudaSuccess alone: rebuilt with
// router_top10_kernel's body skipped it still passes, and that is what is measured. A test
// that reads what the kernel wrote fails on the skipped body.
func TestATestThatOnlyChecksTheLaunchIsFound(t *testing.T) {
	realRunner(t)
	ws := t.TempDir()
	unit := "u7663fc74b8"
	build, test := devVerifyScripts(unit)
	write(t, ws, build, "true")
	write(t, ws, "src/kernels/cuda/router_top10.cu", "__global__ void router_top10_kernel(int* idx) {\n    idx[0] = 1;\n}\n")
	write(t, ws, PortMapPath(unit), "src/kernels/cuda/router_top10.cu\trouter_top10_kernel\tsrc/kernels/cuda/router_top10.cu\trouter_top10_kernel\n")
	own := map[string]bool{"router_top10_kernel": true}
	files := kernelFiles(ws, unit, own, nil, own)
	if len(files["router_top10_kernel"]) != 1 {
		t.Fatalf("%v", files)
	}
	// "runs" the kernel: the result is there only if the body is not skipped
	checks := "! grep -q 'body skipped' src/kernels/cuda/router_top10.cu"
	for name, c := range map[string]struct {
		script    string
		unchecked bool
	}{"launch only": {"true", true}, "reads the result": {checks, false}} {
		write(t, ws, test, c.script)
		unchecked, inconclusive := resultUnchecked(ws, build, test, "", files, time.Minute, time.Minute)
		if (len(unchecked) == 1) != c.unchecked || len(inconclusive) != 0 {
			t.Fatalf("%s: unchecked %v inconclusive %v", name, unchecked, inconclusive)
		}
	}
	// a build that breaks with the body skipped is not judged
	write(t, ws, build, "! grep -q 'body skipped' src/kernels/cuda/router_top10.cu")
	write(t, ws, test, "true")
	if u, inc := resultUnchecked(ws, build, test, "", files, time.Minute, time.Minute); len(u) != 0 || len(inc) != 1 {
		t.Fatalf("unchecked %v inconclusive %v", u, inc)
	}
}

// The copies are built at the same time and tested one after another. 11/14 u41a85163f4's six
// copies were built and tested in turn and every verification that reached this gate took an
// hour; a test run beside another could fail for the shared GPU and read as checking.
func TestTheCopiesAreBuiltTogetherAndTestedInTurn(t *testing.T) {
	realRunner(t)
	ws := t.TempDir()
	unit := "u41a85163f4"
	build, test := devVerifyScripts(unit)
	shared := t.TempDir()
	// each build waits (up to 5 s) for another build to have started beside it and records
	// whether one did; each test fails if another test runs
	write(t, ws, build, "touch "+shared+"/build.$$; for i in $(seq 50); do [ $(ls "+shared+" | grep -c build) -ge 2 ] && { echo together >> "+shared+"/beside; exit 0; }; sleep 0.1; done; echo alone >> "+shared+"/beside")
	write(t, ws, test, "[ -e "+shared+"/test.lock ] && exit 3; touch "+shared+"/test.lock; sleep 0.2; rm "+shared+"/test.lock; exit 0")
	var portMap strings.Builder
	files := map[string][]string{}
	for _, k := range []string{"conv_kernel", "gnorm_kernel", "gate_kernel", "bcast_kernel"} {
		f := "src/kernels/cuda/" + k + ".cu"
		write(t, ws, f, "__global__ void "+k+"(float* x) {\n    x[0] = 1;\n}\n")
		portMap.WriteString(f + "\t" + k + "\t" + f + "\t" + k + "\n")
		files[k] = []string{f}
	}
	write(t, ws, PortMapPath(unit), portMap.String())
	old := mutationCPUs
	defer func() { mutationCPUs = old }()
	mutationCPUs = func() int { return 32 } // four at once
	start := time.Now()
	unchecked, inconclusive := resultUnchecked(ws, build, test, "", files, time.Minute, time.Minute)
	took := time.Since(start)
	if len(unchecked) != 4 || len(inconclusive) != 0 {
		t.Fatalf("every test ran alone and passed: unchecked %v inconclusive %v", unchecked, inconclusive)
	}
	b, _ := os.ReadFile(filepath.Join(shared, "beside"))
	if strings.Contains(string(b), "alone") || strings.Count(string(b), "together") != 4 {
		t.Fatalf("a build ran with no other beside it (beside: %q, took %s)", b, took)
	}
}

// 12/12 p67ab651d04's test.sh ended at 16:56:03 and its verdict came at 17:31:30, nothing logged
// between: what the check of its kernels took is measured, its builds and its tests apart.
func TestTheCheckOfAUnitsKernelsMeasuresWhatItsBuildsAndTestsTook(t *testing.T) {
	realRunner(t)
	ws := t.TempDir()
	unit := "u_mut_times"
	build, test := devVerifyScripts(unit)
	write(t, ws, build, "sleep 0.2")
	write(t, ws, test, "sleep 0.1; exit 1")
	files := map[string][]string{}
	for _, k := range []string{"a_kernel", "b_kernel"} {
		f := "src/" + k + ".cu"
		write(t, ws, f, "__global__ void "+k+"(float* x) {\n    x[0] = 1;\n}\n")
		files[k] = []string{f}
	}
	old := mutationCPUs
	defer func() { mutationCPUs = old }()
	mutationCPUs = func() int { return 16 } // two at once
	_, _, mt := resultUncheckedTimed(ws, build, test, "", files, time.Minute, time.Minute)
	if mt.copies != 2 || mt.parallel != 2 {
		t.Fatalf("copies %d at once %d", mt.copies, mt.parallel)
	}
	if mt.build < 150*time.Millisecond || mt.test < 150*time.Millisecond {
		t.Errorf("builds %s tests %s", mt.build, mt.test)
	}
	if got := fmt.Sprintf(mutationTimesFmt, unit, test, mt.copies, mt.parallel, "1s", "2s"); !strings.Contains(got, "2 copies") || !strings.Contains(got, "2 at a time") {
		t.Errorf("%q", got)
	}
}

// 12/15 l2_norm is defined in src/kernels/cuda/ilu_native_gdn_pre.cu, which u2726a197a5's build.sh
// compiles, and in src/kernels/gpu/gdn_native_pre.cu: the body is skipped in both, the one the
// port map names and the one the build links, and the test reading the result fails.
func TestEveryDefinitionOfTheKernelIsSkipped(t *testing.T) {
	realRunner(t)
	ws := t.TempDir()
	unit := "u2726a197a5"
	build, test := devVerifyScripts(unit)
	write(t, ws, build, "true")
	write(t, ws, "src/kernels/cuda/ilu_native_gdn_pre.cu", "__global__ void l2_norm(float* o) {\n    o[0] = 1;\n}\n")
	write(t, ws, "src/kernels/gpu/gdn_native_pre.cu", "__global__ void\nl2_norm(float* o)\n{\n    o[0] = 1;\n}\n")
	write(t, ws, "tests/u272/test_u272.cu", "__global__ void l2_norm(float* o) { o[0] = 2; }\n")
	write(t, ws, PortMapPath(unit), "src/kernels/cuda/native_gdn_preprocess.cu\tl2_norm\tsrc/kernels/gpu/gdn_native_pre.cu\tl2_norm\n")
	own := map[string]bool{"l2_norm": true}
	files := kernelFiles(ws, unit, own, nil, own)
	if got := strings.Join(files["l2_norm"], " "); got != "src/kernels/cuda/ilu_native_gdn_pre.cu src/kernels/gpu/gdn_native_pre.cu" {
		t.Fatalf("both definitions, not the test's: %q", got)
	}
	// the test reads what the linked copy computed
	write(t, ws, test, "! grep -q 'body skipped' src/kernels/cuda/ilu_native_gdn_pre.cu")
	unchecked, inconclusive := resultUnchecked(ws, build, test, "", files, time.Minute, time.Minute)
	if len(unchecked) != 0 || len(inconclusive) != 0 {
		t.Fatalf("the linked copy skipped, the test fails: unchecked %v inconclusive %v", unchecked, inconclusive)
	}
}

// 12/15 the copies' test runs were not kept: each is said with its exit and its last lines.
func TestEachCopysTestIsSaid(t *testing.T) {
	realRunner(t)
	var buf strings.Builder
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	ws := t.TempDir()
	unit := "u2726a197a5"
	build, test := devVerifyScripts(unit)
	write(t, ws, build, "true")
	write(t, ws, "src/k.cu", "__global__ void l2_norm(float* o) {\n    o[0] = 1;\n}\n")
	write(t, ws, test, "echo 'l2_norm rel=79.2'; echo 'U272 UNIT TESTS FAILED (38)'; exit 1")
	files := map[string][]string{"l2_norm": {"src/k.cu"}}
	unchecked, _ := resultUnchecked(ws, build, test, "", files, time.Minute, time.Minute)
	if len(unchecked) != 0 {
		t.Fatalf("%v", unchecked)
	}
	if got := buf.String(); !strings.Contains(got, "the copy with l2_norm's body skipped (") || !strings.Contains(got, "test.sh exited 1 (<nil>)") || !strings.Contains(got, "its last lines: l2_norm rel=79.2 | U272 UNIT TESTS FAILED (38)") {
		t.Fatalf("%q", got)
	}
}

// 12/25 00:30:31 u3c54588b18's copy with gdn_step_kernel's body skipped passed its test once and
// failed it run again, and the unit passed: a copy that passes once is unchecked, both exits said.
func TestACopyPassingOnceThenFailingIsUnchecked(t *testing.T) {
	realRunner(t)
	ws := t.TempDir()
	unit := "u2726a197a5"
	build, test := devVerifyScripts(unit)
	write(t, ws, build, "true")
	write(t, ws, "src/k.cu", "__global__ void l2_norm(float* o) {\n    o[0] = 1;\n}\n")
	// passes on the first run only
	write(t, ws, test, "if [ -e ran ]; then exit 1; fi; touch ran; exit 0")
	files := map[string][]string{"l2_norm": {"src/k.cu"}}
	unchecked, inconclusive := resultUnchecked(ws, build, test, "", files, time.Minute, time.Minute)
	if len(inconclusive) != 0 || len(unchecked) != 1 || !strings.Contains(unchecked[0], "l2_norm (its copy's test.sh exited 0, then 1 run again)") {
		t.Fatalf("unchecked %v inconclusive %v", unchecked, inconclusive)
	}
	write(t, ws, test, "exit 0")
	if unchecked, _ := resultUnchecked(ws, build, test, "", files, time.Minute, time.Minute); len(unchecked) != 1 {
		t.Fatalf("passing twice: unchecked, got %v", unchecked)
	}
}

// 12/15 06:12 to 06:31 copies were rebuilt alone one after another, nothing saying why their builds
// beside each other had failed.
func TestACopysFailedBuildIsSaid(t *testing.T) {
	realRunner(t)
	var buf strings.Builder
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	ws := t.TempDir()
	unit := "u61716a9a8a"
	build, test := devVerifyScripts(unit)
	// fails the first time in each copy, builds the second
	write(t, ws, build, "if [ -e built ]; then exit 0; fi; touch built; echo 'ld: cannot open output file /tmp/einsteinos_tmp_u/x.o'; exit 1")
	write(t, ws, "src/k.cu", "__global__ void gather_rows_kernel(float* o) {\n    o[0] = 1;\n}\n")
	write(t, ws, test, "exit 1")
	resultUnchecked(ws, build, test, "", map[string][]string{"gather_rows_kernel": {"src/k.cu"}}, time.Minute, time.Minute)
	if got := buf.String(); !strings.Contains(got, "the copy with gather_rows_kernel's body skipped (") || !strings.Contains(got, "failed its build beside the others — built again alone; its last lines: ld: cannot open output file /tmp/einsteinos_tmp_u/x.o") {
		t.Fatalf("%q", got)
	}
}

// 12/15 the copies built at the same time shared the unit's TMPDIR, where what a script keeps at a
// fixed name may be the unit's own build's: each copy has a TMPDIR of its own.
func TestEachCopyBuildsWithATmpdirOfItsOwn(t *testing.T) {
	realRunner(t)
	ws := t.TempDir()
	unit := "u2726a197a5"
	build, test := devVerifyScripts(unit)
	// a script keeping its object at a fixed name under TMPDIR, reused when there
	write(t, ws, build, "[ -e \"$TMPDIR/k.o\" ] || cp src/k.cu \"$TMPDIR/k.o\"; cp \"$TMPDIR/k.o\" built.cu")
	write(t, ws, test, "grep -q 'body skipped' built.cu && exit 1; exit 0")
	src := "__global__ void a(float* o) {\n o[0]=1;\n}\n__global__ void b(float* o) {\n o[0]=2;\n}\n"
	write(t, ws, "src/k.cu", src)
	unitTmp := t.TempDir()
	write(t, unitTmp, "k.o", src) // the unit's own build left it, unchanged
	keepCPUs := mutationCPUs
	mutationCPUs = func() int { return 16 }
	defer func() { mutationCPUs = keepCPUs }()
	files := map[string][]string{"a": {"src/k.cu"}, "b": {"src/k.cu"}}
	unchecked, inconclusive := resultUnchecked(ws, build, test, "export TMPDIR="+unitTmp+"; ", files, time.Minute, time.Minute)
	if len(unchecked) != 0 || len(inconclusive) != 0 {
		t.Fatalf("each copy built from its own source: unchecked %v inconclusive %v", unchecked, inconclusive)
	}
}

// 12/15 16:37 to 16:45 p7a60e039c0's copies wrote /tmp/baloon_unit_p150f_build/ alike, failing
// beside each other: what a build writes outside the workspace and TMPDIR is found, and copies
// built one at a time are each tested on what they built.
func TestCopiesWritingOutsideThemselvesAreBuiltOneAtATime(t *testing.T) {
	realRunner(t)
	unit := "p7a60e039c0"
	ws := t.TempDir()
	out := t.TempDir() // a fixed path outside the workspace, as /tmp/baloon_unit_p150f_build
	pl := probeLog{Wrote: map[string]bool{
		filepath.Join(ws, "build", "x"):        true,
		filepath.Join(unitTmpDir(unit), "a.o"): true,
		filepath.Join(out, "hdr_check.cpp"):    true,
		"/dev/null":                            true,
	}}
	if got := outsideWrites(ws, unit, pl); len(got) != 1 || got[0] != filepath.Join(out, "hdr_check.cpp") {
		t.Fatalf("%v", got)
	}
	build, test := devVerifyScripts(unit)
	// the build leaves its "binary" at the fixed path; the test reads it there
	write(t, ws, build, "cp src/k.cu "+out+"/bin.cu")
	write(t, ws, test, "grep -q 'body skipped' "+out+"/bin.cu && exit 1; exit 0")
	write(t, ws, "src/k.cu", "__global__ void a(float* o) {\n o[0]=1;\n}\n__global__ void b(float* o) {\n o[0]=2;\n}\n")
	files := map[string][]string{"a": {"src/k.cu"}, "b": {"src/k.cu"}}
	unchecked, inconclusive, mt := resultUncheckedOneAtATime(ws, build, test, "", files, time.Minute, time.Minute)
	if len(unchecked) != 0 || len(inconclusive) != 0 || mt.copies != 2 || mt.parallel != 1 {
		t.Fatalf("unchecked %v inconclusive %v %+v", unchecked, inconclusive, mt)
	}
}

// 12/15 17:58:27 a seventh copy of p7a60e039c0 was built one at a time: the limit holds.
func TestCopiesOneAtATimeAreAtMostTheLimit(t *testing.T) {
	realRunner(t)
	ws := t.TempDir()
	build, test := devVerifyScripts("p7a60e039c0")
	write(t, ws, build, "true")
	write(t, ws, test, "exit 1")
	var src strings.Builder
	files := map[string][]string{}
	for i := 0; i < mutationMaxKernels+3; i++ {
		k := fmt.Sprintf("k%02d", i)
		fmt.Fprintf(&src, "__global__ void %s(float* o) {\n o[0]=1;\n}\n", k)
		files[k] = []string{"src/k.cu"}
	}
	write(t, ws, "src/k.cu", src.String())
	_, _, mt := resultUncheckedOneAtATime(ws, build, test, "", files, time.Minute, time.Minute)
	if mt.copies != mutationMaxKernels {
		t.Fatalf("copies %d, limit %d", mt.copies, mutationMaxKernels)
	}
}
