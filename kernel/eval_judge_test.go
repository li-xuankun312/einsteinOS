package kernel

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeWheel: a transformers wheel holding the given model directories and import_utils.py.
func fakeWheel(t *testing.T, models []string, torchMin string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, m := range models {
		w, _ := z.Create("transformers/models/" + m + "/modeling_" + m + ".py")
		w.Write([]byte("# " + m))
	}
	w, _ := z.Create("transformers/utils/import_utils.py")
	if torchMin != "" {
		w.Write([]byte(`logger.warning_once(f"Disabling PyTorch because PyTorch >= ` + torchMin + ` is required but found {torch_version}")`))
	}
	z.Close()
	return b.Bytes()
}

// fakePyPI serves /pypi/transformers/json and the wheels it names; it counts the downloads.
func fakePyPI(t *testing.T, rel map[string]struct {
	models   []string
	reqPy    string
	torchMin string
}) (*httptest.Server, *int) {
	downloads := 0
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/pypi/transformers/json", func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{"releases": map[string]any{}}
		for v, x := range rel {
			out["releases"].(map[string]any)[v] = []map[string]any{{
				"filename": "transformers-" + v + "-py3-none-any.whl", "requires_python": x.reqPy,
				"url": srv.URL + "/files/" + v + ".whl"}}
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/files/", func(w http.ResponseWriter, r *http.Request) {
		v := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/files/"), ".whl")
		b := fakeWheel(t, rel[v].models, rel[v].torchMin)
		var last int
		// the names are read from the end, by Range, as PyPI's files allow
		if n, _ := fmt.Sscanf(r.Header.Get("Range"), "bytes=-%d", &last); n == 1 {
			from := max(len(b)-last, 0)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(b)-1, len(b)))
			w.WriteHeader(http.StatusPartialContent)
			w.Write(b[from:])
			return
		}
		downloads++
		w.Write(b)
	})
	srv = httptest.NewServer(mux)
	return srv, &downloads
}

// The transformers a model's judge needs is measured, not assumed: the first release whose
// wheel ships models/<model_type>/, and from it on the newest whose Requires-Python this
// machine's python3 meets, with the torch it requires. 11/20 on cc-1c97a71e python3 is 3.10
// with the GPU stack's torch 2.1 and transformers 4.51.3, which has no Qwen3_5MoeForCausalLM:
// qwen3_5_moe first ships in 5.2.0 (Requires-Python >=3.10.0, PyTorch >= 2.4), the newest,
// 5.23.0, requires Python >=3.11.0.
func TestTheJudgesTransformersIsMeasuredFromTheReleases(t *testing.T) {
	type r = struct {
		models   []string
		reqPy    string
		torchMin string
	}
	srv, downloads := fakePyPI(t, map[string]r{
		"4.51.3": {[]string{"qwen3_moe"}, ">=3.9.0", "2.1"},
		"4.57.6": {[]string{"qwen3_moe"}, ">=3.9.0", "2.2"},
		"5.1.0":  {[]string{"qwen3_moe"}, ">=3.10.0", "2.4"},
		"5.2.0":  {[]string{"qwen3_moe", "qwen3_5_moe"}, ">=3.10.0", "2.4"},
		"5.4.0":  {[]string{"qwen3_moe", "qwen3_5_moe"}, ">=3.10.0", "2.4"},
		"5.23.0": {[]string{"qwen3_moe", "qwen3_5_moe"}, ">=3.11.0", "2.4"},
	})
	defer srv.Close()
	old := judgePyPI
	judgePyPI = srv.URL
	defer func() { judgePyPI = old }()

	spec, err := measureJudgeSpec("qwen3_5_moe", "3.10.12")
	if err != nil {
		t.Fatal(err)
	}
	if spec.FirstWithModel != "5.2.0" || spec.Transformers != "5.4.0" || spec.Torch != "2.4" {
		t.Fatalf("%+v: want first 5.2.0, the newest for python 3.10 (5.4.0), torch >= 2.4", spec)
	}
	if *downloads > 5 {
		t.Fatalf("%d wheels downloaded for six releases", *downloads)
	}
	if _, err := measureJudgeSpec("qwen9_moe", "3.10.12"); err == nil || !strings.Contains(err.Error(), "qwen9_moe") {
		t.Fatalf("a model no release ships: %v", err)
	}
	if s, err := measureJudgeSpec("qwen3_5_moe", "3.8.10"); err == nil {
		t.Fatalf("python 3.8 meets none of them, got %+v", s)
	}
}

// What config.json says the model is: model_type at its top.
func TestTheModelTypeIsReadFromConfig(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "config.json"), []byte(`{"architectures":["Qwen3_5MoeForCausalLM"],"model_type":"qwen3_5_moe","text_config":{"model_type":"qwen3_5_moe_text"}}`), 0o644)
	if m := modelType(d); m != "qwen3_5_moe" {
		t.Fatalf("%q", m)
	}
}

// The judge's environment is a venv of its own under the kernel's state — never the system
// python's packages, where the GPU stack's torch (2.1 on cc-1c97a71e) has to stay as it is —
// with CPU torch at least the version measured and that transformers; each install goes
// directly, then with the machine's proxy; built once, the next judge reuses it.
func TestTheJudgeEnvironmentIsBuiltApartAndReused(t *testing.T) {
	home := t.TempDir()
	oldHome, oldRun := judgeHome, judgeRunFn
	judgeHome = func() string { return home }
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:1080")
	defer func() { judgeHome, judgeRunFn = oldHome, oldRun }()
	var calls []string
	torchTries := 0
	judgeRunFn = func(env []string, name string, args ...string) (string, error) {
		line := name + " " + strings.Join(args, " ")
		proxied := false
		for _, e := range env {
			if strings.HasPrefix(strings.ToUpper(e), "ALL_PROXY=") {
				proxied = true
			}
		}
		calls = append(calls, fmt.Sprintf("%v %s", proxied, line))
		switch {
		case strings.Contains(line, "-m venv"):
			os.MkdirAll(filepath.Join(args[len(args)-1], "bin"), 0o755)
		case strings.Contains(line, "whl/cpu"):
			torchTries++
			if !proxied {
				return "ERROR: Could not find a version that satisfies the requirement torch>=2.6", fmt.Errorf("exit status 1")
			}
		case strings.Contains(line, "transformers.__version__"):
			return "transformers 5.20.2 torch 2.6.0+cpu", nil
		}
		return "", nil
	}
	spec := judgeSpec{ModelType: "qwen3_5_moe", FirstWithModel: "5.2.0", Transformers: "5.20.2", RequiresPython: ">=3.10.0", Torch: "2.6", Python: "3.10.12"}
	py, versions, err := buildJudgeEnv(spec, "Qwen3_5MoeForCausalLM")
	if err != nil {
		t.Fatal(err, calls)
	}
	if !strings.HasPrefix(py, home) || versions != "transformers 5.20.2 torch 2.6.0+cpu" {
		t.Fatalf("%s %q", py, versions)
	}
	all := strings.Join(calls, "\n")
	for _, want := range []string{"python3 -m venv", "torch>=2.6", "transformers==5.20.2", "safetensors", "accelerate"} {
		if !strings.Contains(all, want) {
			t.Fatalf("missing %q in\n%s", want, all)
		}
	}
	var torchCalls []string
	for _, c := range calls {
		if strings.Contains(c, "whl/cpu") {
			torchCalls = append(torchCalls, c)
		}
	}
	if torchTries != 2 || !strings.HasPrefix(torchCalls[0], "false") || !strings.HasPrefix(torchCalls[1], "true") {
		t.Fatalf("torch: directly, then with the proxy:\n%s", all)
	}
	calls = nil
	if _, _, err := buildJudgeEnv(spec, "Qwen3_5MoeForCausalLM"); err != nil || len(calls) != 1 || !strings.Contains(calls[0], "transformers.__version__") {
		t.Fatalf("built once, then reused: %v\n%s", err, strings.Join(calls, "\n"))
	}
}

// The measurement is kept beside the environments: the next judge of the same model type on
// the same python reads it instead of downloading the wheels again (five for 22 s against PyPI
// on 11/20).
func TestTheJudgeSpecIsMeasuredOncePerModelTypeAndPython(t *testing.T) {
	type r = struct {
		models   []string
		reqPy    string
		torchMin string
	}
	srv, downloads := fakePyPI(t, map[string]r{
		"5.1.0": {[]string{"qwen3_moe"}, ">=3.10.0", "2.4"},
		"5.2.0": {[]string{"qwen3_5_moe"}, ">=3.10.0", "2.4"},
	})
	defer srv.Close()
	oldP, oldH := judgePyPI, judgeHome
	home := t.TempDir()
	judgePyPI, judgeHome = srv.URL, func() string { return home }
	defer func() { judgePyPI, judgeHome = oldP, oldH }()
	a, err := judgeSpecFor("qwen3_5_moe", "3.10.12")
	first := *downloads
	b, err2 := judgeSpecFor("qwen3_5_moe", "3.10.12")
	if err != nil || err2 != nil || a != b || a.Transformers != "5.2.0" || *downloads != first {
		t.Fatalf("%+v %+v %v %v downloads %d then %d", a, b, err, err2, first, *downloads)
	}
}

// 11/22 16:31-16:58 the judge's environment took 27 minutes to fail, and the next
// verification began the same: a failure is not tried again for judgeFailHold
func TestAJudgeEnvironmentThatFailedIsNotTriedAgainForAWhile(t *testing.T) {
	key := "/m|XForCausalLM"
	t0 := time.Date(2026, 11, 22, 16, 31, 53, 0, time.Local)
	if _, ok := judgeFailedRecently(key, t0); ok {
		t.Fatal("a failure before any attempt")
	}
	judgeNoteFailed(key, fmt.Errorf("through socks5h://127.0.0.1:1080: EOF"), t0, t0.Add(27*time.Minute))
	err, ok := judgeFailedRecently(key, t0.Add(30*time.Minute))
	if !ok || !strings.Contains(err.Error(), "EOF (the attempt at 16:31:53, 27m0s, failed so; not tried again before 17:31:53)") {
		t.Fatalf("%v %v", ok, err)
	}
	if _, ok := judgeFailedRecently(key, t0.Add(61*time.Minute)); ok {
		t.Fatal("still held after judgeFailHold")
	}
}

func TestAFileTheJudgeCannotFetchIsReadFromItsWheelDirectory(t *testing.T) {
	home := t.TempDir()
	old := judgeHome
	judgeHome = func() string { return home }
	defer func() { judgeHome = old }()
	if n := judgeLocalName("https://files.pythonhosted.org/packages/03/b8/x/transformers-4.57.6-py3-none-any.whl"); n != "transformers-4.57.6-py3-none-any.whl" {
		t.Fatal(n)
	}
	if n := judgeLocalName("https://pypi.org/pypi/transformers/json"); n != "transformers.json" {
		t.Fatal(n)
	}
	u := "http://127.0.0.1:1/packages/transformers-9.9.9-py3-none-any.whl"
	_, err := judgeGet(u)
	if err == nil || !strings.Contains(err.Error(), "the file put at "+filepath.Join(home, "wheels", "transformers-9.9.9-py3-none-any.whl")+" is read instead") {
		t.Fatalf("the failure does not say where the file may be put: %v", err)
	}
	os.MkdirAll(filepath.Join(home, "wheels"), 0o755)
	os.WriteFile(filepath.Join(home, "wheels", "transformers-9.9.9-py3-none-any.whl"), []byte("PK"), 0o644)
	if b, err := judgeGet(u); err != nil || string(b) != "PK" {
		t.Fatalf("the file put there was not read: %q %v", b, err)
	}
}

// 11/22 the judge's fetch said only why the proxy failed; the direct route had failed first
func TestAFetchThatFailsSaysWhyOnEveryRoute(t *testing.T) {
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:1")
	_, err := judgeFetch("http://127.0.0.1:1/x.whl")
	if err == nil || !strings.Contains(err.Error(), "directly: ") || !strings.Contains(err.Error(), "through socks5h://127.0.0.1:1: ") {
		t.Fatalf("%v", err)
	}
}

// 11/23 this machine's pip read the Tsinghua mirror through the SOCKS proxy (32750 bytes in 3
// minutes) while pypi.org answered directly in seconds: the judge's pip reads no pip.conf and
// no PIP_ variable of the machine, and names its index
func TestTheJudgesPipTakesNoneOfTheMachinesPipSettings(t *testing.T) {
	home := t.TempDir()
	oldHome, oldRun := judgeHome, judgeRunFn
	judgeHome = func() string { return home }
	defer func() { judgeHome, judgeRunFn = oldHome, oldRun }()
	t.Setenv("PIP_INDEX_URL", "https://mirrors.tuna.tsinghua.edu.cn/pypi/web/simple")
	t.Setenv("PIP_PROXY", "socks5://127.0.0.1:1080")
	var pipCalls []string
	judgeRunFn = func(env []string, name string, args ...string) (string, error) {
		line := name + " " + strings.Join(args, " ")
		if strings.Contains(line, "-m venv") {
			os.MkdirAll(filepath.Join(args[len(args)-1], "bin"), 0o755)
		}
		if strings.Contains(line, "-m pip") {
			cfg := ""
			for _, e := range env {
				if strings.HasPrefix(e, "PIP_") && !strings.HasPrefix(e, "PIP_CONFIG_FILE=") {
					t.Fatalf("the machine's %s reached the judge's pip", e)
				}
				if strings.HasPrefix(e, "PIP_CONFIG_FILE=") {
					cfg = e
				}
			}
			if cfg != "PIP_CONFIG_FILE="+os.DevNull {
				t.Fatalf("the judge's pip reads a pip.conf: %q", cfg)
			}
			pipCalls = append(pipCalls, line)
		}
		if strings.Contains(line, "transformers.__version__") {
			return "transformers 5.20.2 torch 2.6.0+cpu", nil
		}
		return "", nil
	}
	spec := judgeSpec{ModelType: "qwen3_5_moe", Transformers: "5.20.2", Torch: "2.6", Python: "3.10.12"}
	if _, _, err := buildJudgeEnv(spec, "Qwen3_5MoeForCausalLM"); err != nil {
		t.Fatal(err)
	}
	for _, c := range pipCalls {
		if !strings.Contains(c, "--index-url "+judgePyPI+"/simple") && !strings.Contains(c, "--index-url "+judgeTorchIndex) {
			t.Fatalf("a pip step names no index: %s", c)
		}
	}
}

func TestTheJudgeRunsWithoutTheMachinesPythonPath(t *testing.T) {
	env := judgeEnviron([]string{"PATH=/usr/bin", "PYTHONPATH=/usr/local/corex/lib64/python3/dist-packages",
		"PYTHONHOME=/usr/local", "PYTHONSTARTUP=/root/.pythonrc", "PYTHONUSERBASE=/root/.local", "PYTHONNOUSERSITE=0", "HOME=/root"})
	if got := strings.Join(env, " "); got != "PATH=/usr/bin HOME=/root PYTHONNOUSERSITE=1" {
		t.Fatalf("%s", got)
	}

	home := t.TempDir()
	oldHome, oldRun := judgeHome, judgeRunFn
	judgeHome = func() string { return home }
	t.Setenv("PYTHONPATH", "/usr/local/corex/lib64/python3/dist-packages")
	defer func() { judgeHome, judgeRunFn = oldHome, oldRun }()
	var leaked []string
	judgeRunFn = func(env []string, name string, args ...string) (string, error) {
		line := name + " " + strings.Join(args, " ")
		for _, e := range env {
			if strings.HasPrefix(e, "PYTHONPATH=") {
				leaked = append(leaked, line)
			}
		}
		switch {
		case strings.Contains(line, "-m venv"):
			os.MkdirAll(filepath.Join(args[len(args)-1], "bin"), 0o755)
		case strings.Contains(line, "transformers.__version__"):
			return "transformers 5.20.2 torch 2.6.0+cpu", nil
		}
		return `{"class": "Qwen3_5MoeForCausalLM", "argmax": [1]}`, nil
	}
	spec := judgeSpec{ModelType: "qwen3_5_moe", FirstWithModel: "5.2.0", Transformers: "5.20.2", RequiresPython: ">=3.10.0", Torch: "2.6", Python: "3.10.12"}
	py, _, err := buildJudgeEnv(spec, "Qwen3_5MoeForCausalLM")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := teacherForcedRun(py, "script.py", "spec.json"); err != nil {
		t.Fatal(err)
	}
	if len(leaked) > 0 {
		t.Fatalf("PYTHONPATH reached:\n%s", strings.Join(leaked, "\n"))
	}
}

// 12/07 a2c4a1f8, deployed after 58e31738 went down, had no judge wheel and could not fetch
// transformers': the wheel directory is on the disk that outlives the machine, and a file
// fetched once is kept there.
func TestTheJudgesWheelsAreKeptOnTheDiskThatOutlivesTheMachine(t *testing.T) {
	crash := t.TempDir()
	t.Setenv("EINSTEINOS_CRASH_DIR", crash)
	if d := judgeWheelDir(); d != filepath.Join(crash, "judge_wheels") {
		t.Fatalf("%q", d)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("PK-fetched")) }))
	u := srv.URL + "/packages/transformers-9.9.8-py3-none-any.whl"
	if b, err := judgeGet(u); err != nil || string(b) != "PK-fetched" {
		t.Fatalf("%q %v", b, err)
	}
	srv.Close()
	if b, err := judgeGet(u); err != nil || string(b) != "PK-fetched" {
		t.Fatalf("the fetched file was not kept: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(crash, "judge_wheels", "transformers-9.9.8-py3-none-any.whl")); err != nil {
		t.Fatal(err)
	}
	// an index's answer changes with each release: not kept
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) }))
	defer srv.Close()
	if _, err := judgeGet(srv.URL + "/pypi/transformers/json"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(crash, "judge_wheels", "transformers.json")); err == nil {
		t.Fatal("an index's answer was kept")
	}
}

// pip's downloads, torch's among them, are cached on the disk that outlives the machine when there
// is one, and the machine's own pip settings are still left out.
func TestPipsDownloadsAreCachedOnTheDiskThatOutlivesTheMachine(t *testing.T) {
	env := []string{"PATH=/bin", "PIP_INDEX_URL=http://x", "pip_cache_dir=/tmp/y"}
	t.Setenv("EINSTEINOS_CRASH_DIR", "")
	got := strings.Join(judgePipEnv(env), " ")
	if strings.Contains(got, "PIP_INDEX_URL") || strings.Contains(got, "pip_cache_dir") || strings.Contains(got, "PIP_CACHE_DIR") {
		t.Fatalf("%s", got)
	}
	crash := t.TempDir()
	t.Setenv("EINSTEINOS_CRASH_DIR", crash)
	if got := strings.Join(judgePipEnv(env), " "); !strings.Contains(got, "PIP_CACHE_DIR="+filepath.Join(crash, "judge_pip_cache")) {
		t.Fatalf("%s", got)
	}
}

// 12/07 the runs of 11:54, 15:11 and 15:24 each failed on a different transformers wheel —
// 5.26.0, 4.55.1, 4.37.0 — the next step of the same halving, and the text named only the one
// that failed: a failed fetch says which wheels the search had read and where they may be put.
func TestAFailedJudgeSearchSaysWhichWheelsItHadRead(t *testing.T) {
	type r = struct {
		models   []string
		reqPy    string
		torchMin string
	}
	rels := map[string]r{}
	for _, v := range []string{"4.37.0", "4.51.3", "4.55.1", "5.1.0", "5.2.0", "5.26.0"} {
		m := []string{"qwen3_moe"}
		if v >= "5.2.0" {
			m = append(m, "qwen3_5_moe")
		}
		rels[v] = r{m, ">=3.9.0", "2.4"}
	}
	srv, _ := fakePyPI(t, rels)
	old := judgePyPI
	judgePyPI = srv.URL
	defer func() { judgePyPI = old }()
	home := t.TempDir()
	oldHome := judgeHome
	judgeHome = func() string { return home }
	defer func() { judgeHome = oldHome }()
	t.Setenv("EINSTEINOS_CRASH_DIR", "")
	// the index is read, and the first wheel the search asks for cannot be fetched
	idx, err := judgeGet(judgePyPI + "/pypi/transformers/json")
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(home, "wheels"), 0o755)
	os.WriteFile(filepath.Join(home, "wheels", "transformers.json"), idx, 0o644)
	srv.Close()
	_, err = measureJudgeSpec("qwen3_5_moe", "3.10.12")
	if err == nil {
		t.Fatal("the fetch did not fail")
	}
	for _, w := range []string{
		"the search for the first release shipping the model's directory halves 6 releases, a wheel at a time",
		"it had read none yet",
		"5.26.0.whl is read instead",
		"each wheel it reads may be put in " + filepath.Join(home, "wheels"),
		"a wheel put there is read by every later search",
	} {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("missing %q in %v", w, err)
		}
	}
	// the wheels it did read are named: the newest, put there by hand, is read and the next is not
	os.WriteFile(filepath.Join(home, "wheels", "5.26.0.whl"), fakeWheel(t, []string{"qwen3_moe", "qwen3_5_moe"}, "2.4"), 0o644)
	_, err = measureJudgeSpec("qwen3_5_moe", "3.10.12")
	if err == nil || !strings.Contains(err.Error(), "it had read 5.26.0") {
		t.Fatalf("%v", err)
	}
}

// 12/07 the judge's four attempts between 17:05 and 18:27 each ended "HTTP 200 context deadline
// exceeded" on the same wheel, each starting again from its first byte: what an attempt read is
// kept and the next asks for the rest.
func TestAWheelReadInPartIsFetchedOnFromWhereItStopped(t *testing.T) {
	full := bytes.Repeat([]byte("W"), 5000)
	chunk := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		from, code := 0, http.StatusOK
		if h := r.Header.Get("Range"); h != "" {
			fmt.Sscanf(h, "bytes=%d-", &from)
			if from >= len(full) {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(full)-1, len(full)))
			code = http.StatusPartialContent
		}
		// the reply says how much is coming, as the real one does, and then stops short of it,
		// as a body that runs out of time does
		w.Header().Set("Content-Length", fmt.Sprint(len(full)-from))
		w.WriteHeader(code)
		chunk++
		end := min(from+2000, len(full))
		w.Write(full[from:end])
	}))
	defer srv.Close()
	crash := t.TempDir()
	t.Setenv("EINSTEINOS_CRASH_DIR", crash)
	home := t.TempDir()
	oldHome := judgeHome
	judgeHome = func() string { return home }
	defer func() { judgeHome = oldHome }()
	u := srv.URL + "/packages/transformers-9.9.9-py3-none-any.whl"
	// each attempt reads 2000 more bytes; the third completes the file
	var got []byte
	for i := 0; i < 3; i++ {
		b, err := judgeGet(u)
		if err == nil {
			got = b
			break
		}
		if !strings.Contains(err.Error(), "byte(s) of it read so far, kept; the next attempt asks for the rest") {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if !bytes.Equal(got, full) {
		t.Fatalf("%d bytes of %d after 3 attempts, %d chunks", len(got), len(full), chunk)
	}
	// the finished wheel is kept whole, its part file gone, and read without the network
	kept := filepath.Join(crash, "judge_wheels", "transformers-9.9.9-py3-none-any.whl")
	if b, err := os.ReadFile(kept); err != nil || !bytes.Equal(b, full) {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(kept + ".part"); err == nil {
		t.Fatal("the part file stayed beside the whole one")
	}
	srv.Close()
	if b, err := judgeGet(u); err != nil || !bytes.Equal(b, full) {
		t.Fatalf("%v", err)
	}
}

// 12/07 the search for the first release shipping models/qwen3_5_moe/ halves 252 releases, about
// eight ~10 MB wheels, only to ask whether one directory is in each, and every attempt ran out of
// time in a body: the names are read from the end of a wheel, by Range, without the whole file.
func TestTheNamesOfAWheelAreReadFromItsEndWithoutTheWholeFile(t *testing.T) {
	whl := fakeWheel(t, []string{"qwen3_moe", "qwen3_5_moe"}, "2.4")
	pad := bytes.Repeat([]byte("PAD-"), 800000) // 3.2 MB of head no one needs to read
	full := append(append([]byte{}, pad...), whl...)
	sent := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Range")
		var last int
		n, _ := fmt.Sscanf(h, "bytes=-%d", &last)
		if h == "" || n != 1 {
			t.Errorf("the whole file was asked for: %q", h)
			w.Write(full)
			return
		}
		from := max(len(full)-last, 0)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(full)-1, len(full)))
		w.WriteHeader(http.StatusPartialContent)
		sent += len(full) - from
		w.Write(full[from:])
	}))
	defer srv.Close()
	names, err := zipNamesFromEnd(srv.URL + "/packages/transformers-9.9.9-py3-none-any.whl")
	if err != nil {
		t.Fatal(err)
	}
	var has bool
	for _, n := range names {
		if strings.HasPrefix(n, "transformers/models/qwen3_5_moe/") {
			has = true
		}
	}
	if !has {
		t.Fatalf("%v", names)
	}
	if sent > zipEndBytes+1024 || sent >= len(full) {
		t.Fatalf("%d of %d bytes read to list the names", sent, len(full))
	}
}

func TestAZipsNamesAreReadFromATailHoldingItsCentralDirectory(t *testing.T) {
	whl := fakeWheel(t, []string{"qwen3_5_moe"}, "2.4")
	full := append(bytes.Repeat([]byte("x"), 1000), whl...)
	names, err := zipNamesIn(full[900:], int64(len(full)), 900)
	if err != nil || len(names) == 0 {
		t.Fatalf("%v %v", names, err)
	}
	// a tail without the end record is no zip
	if _, err := zipNamesIn(full[:200], int64(len(full)), 0); err == nil {
		t.Fatal("a head was read as a zip")
	}
	if _, _, err := contentRange("bytes */5"); err == nil {
		t.Fatal("an unsatisfied range")
	}
	total, from, err := contentRange("bytes 900-1999/2000")
	if err != nil || total != 2000 || from != 900 {
		t.Fatalf("%d %d %v", total, from, err)
	}
}
