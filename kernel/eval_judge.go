package kernel

// eval_judge.go — the judge of the integration's tokens (eval_correct.go) runs the class the
// model's config.json names; which transformers ships that class, and what it needs, is
// measured from the releases themselves.
//
// 11/20 on cc-1c97a71e python3 is 3.10 with the GPU stack's torch 2.1 and transformers 4.51.3,
// which has no Qwen3_5MoeForCausalLM: the judge 96a50570 runs in "python3" could not load the
// class the model names, whatever the port generated. qwen3_5_moe first ships in transformers
// 5.2.0 (Requires-Python >=3.10.0; it disables PyTorch below 2.4), the newest release, 5.23.0,
// requires Python >=3.11.0.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// judgePyPI: where the releases are read (a variable for tests).
var judgePyPI = "https://pypi.org"

// judgeHTTPTimeout bounds one request; a wheel is ~10 MB.
var judgeHTTPTimeout = 5 * time.Minute

// judgeSpec: what the judge needs, measured.
type judgeSpec struct {
	ModelType      string `json:"model_type"`
	FirstWithModel string `json:"first_with_model"` // the first release whose wheel ships models/<model_type>/
	Transformers   string `json:"transformers"`     // the newest release from it on this python meets
	RequiresPython string `json:"requires_python"`
	Torch          string `json:"torch"` // "PyTorch >= X is required" in its import_utils.py; "" when it says none
	Python         string `json:"python"`
}

// modelType: the model_type at the top of the model directory's config.json.
func modelType(modelDir string) string {
	b, err := os.ReadFile(modelDir + "/config.json")
	if err != nil {
		return ""
	}
	var c struct {
		ModelType string `json:"model_type"`
	}
	if json.Unmarshal(b, &c) != nil {
		return ""
	}
	return c.ModelType
}

// judgeWheelDir: where a file the judge fetches (a transformers wheel, PyPI's transformers
// index) may be put by hand when this machine cannot fetch it — read instead of the network,
// and given to pip as --find-links. 11/22 16:58:29 transformers-4.57.6's wheel ended in EOF
// through the proxy, and the judge had no other way to it.
//
// On a disk that outlives the machine when there is one (EINSTEINOS_CRASH_DIR, crashDir), so what
// was put there or fetched once is there for the machine rebuilt or another one: 12/07 a2c4a1f8,
// deployed after 58e31738 went down at 07:15, had no judge environment and no wheel, its
// download of transformers-4.55.1's ended in a timeout and an EOF, and the judge built on
// 58e31738 was gone with that machine's /root.
func judgeWheelDir() string {
	if d := crashDir(); d != "" {
		return filepath.Join(d, "judge_wheels")
	}
	return filepath.Join(judgeHome(), "wheels")
}

// judgeLocalName: the name a fetched URL is kept under in judgeWheelDir.
func judgeLocalName(u string) string {
	p := strings.TrimSuffix(u, "/")
	if base := path.Base(p); base != "json" {
		return base
	}
	return path.Base(path.Dir(p)) + ".json"
}

// %[1]v the error, %[2]s where the file may be put
// %[1]d the bytes an attempt has read of the file so far
const judgeHadFmt = " (%[1]d byte(s) of it read so far, kept; the next attempt asks for the rest)"

// judgeHadText: what of the file is already read, when any is.
func judgeHadText(had []byte) string {
	if len(had) == 0 {
		return ""
	}
	return fmt.Sprintf(judgeHadFmt, len(had))
}

const judgeGetFailedFmt = "%[1]v — the file put at %[2]s is read instead"

// judgeGet: u from judgeWheelDir when it is there, else GET u directly, then through the
// machine's proxy (ref_proxy.go).
func judgeGet(u string) ([]byte, error) {
	local := filepath.Join(judgeWheelDir(), judgeLocalName(u))
	if b, err := os.ReadFile(local); err == nil {
		return b, nil
	}
	// a wheel is kept, and what of it one attempt read is kept too, so the next attempt asks for
	// the rest instead of the whole file again
	part := ""
	if crashDir() != "" && strings.HasSuffix(local, ".whl") && os.MkdirAll(filepath.Dir(local), 0o755) == nil {
		part = local + ".part"
	}
	b, err := judgeFetchFrom(u, part)
	if err != nil {
		return nil, fmt.Errorf(judgeGetFailedFmt, err, local)
	}
	if part != "" {
		os.WriteFile(part, b, 0o644)
		os.Rename(part, local)
	}
	return b, nil
}

// judgeFetch: GET u directly, then through the machine's proxy.
func judgeFetch(u string) ([]byte, error) { return judgeFetchFrom(u, "") }

// judgeFetchFrom: judgeFetch, keeping in part (when given) what each attempt read of u and
// asking the next for the rest of it, by Range. A wheel is ~10 MB and a reply that comes slowly
// enough runs out of time in the middle of its body every time it is fetched whole: 12/07 the
// judge's four attempts between 17:05 and 18:27 each ended "HTTP 200 context deadline exceeded"
// on transformers-5.27.0-py3-none-any.whl, the first wheel of a search through 252 releases,
// each starting again from its first byte.
func judgeFetchFrom(u, part string) ([]byte, error) {
	var had []byte
	if part != "" {
		had, _ = os.ReadFile(part)
	}
	var errs []string
	for _, proxy := range refFetchRoutes() {
		tr := &http.Transport{}
		if proxy != "" {
			if pu, err := url.Parse(proxy); err == nil {
				tr.Proxy = http.ProxyURL(pu)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), judgeHTTPTimeout)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		if len(had) > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", len(had)))
		}
		resp, err := (&http.Client{Transport: tr}).Do(req)
		if err != nil {
			cancel()
			errs = append(errs, fmt.Sprintf("%s: %v%s", refRouteName(proxy), err, judgeHadText(had)))
			continue
		}
		// 206 answers the Range and carries the rest; 200 ignores it and carries the whole file
		whole := resp.StatusCode == http.StatusOK
		rest := resp.StatusCode == http.StatusPartialContent && len(had) > 0
		// read on error too: a body that runs out of time in the middle still read a prefix
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		if rest {
			b = append(append([]byte{}, had...), b...)
		}
		// a body that ends early is a part of the file, not the file: the reply says how long it
		// is, and a shorter one is read on from, never taken whole
		if err == nil && (whole || rest) && resp.ContentLength >= 0 && int64(len(b)) < int64(len(had))+resp.ContentLength {
			err = fmt.Errorf("the body ended after %d of its %d bytes", int64(len(b))-int64(len(had)), resp.ContentLength)
		}
		if err == nil && (whole || rest) {
			return b, nil
		}
		if (whole || rest) && len(b) > len(had) && part != "" {
			os.WriteFile(part, b, 0o644) // the prefix this attempt read, for the next to go on from
			had = b
		}
		errs = append(errs, fmt.Sprintf("%s: %s: HTTP %d %v%s", refRouteName(proxy), u, resp.StatusCode, err, judgeHadText(had)))
	}
	// every route's failure: 11/22 16:58 and 19:14 only the proxy's was given, and the direct
	// route — which curl took in 2 s at 22:3x — failed unseen
	return nil, errors.New(strings.Join(errs, "; "))
}

type judgeRelease struct {
	version, url, requiresPython string
	parts                        []int
}

var stableVersionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

func versionParts(v string) []int {
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			break
		}
		out = append(out, n)
	}
	return out
}

func versionCmp(a, b []int) int {
	for i := 0; i < len(a) || i < len(b); i++ {
		x, y := 0, 0
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// pythonMeets: whether python version v meets a Requires-Python specifier (">=3.10.0",
// ">=3.9,<4", "!=3.0.*"); an empty one is met.
func pythonMeets(v, spec string) bool {
	pv := versionParts(v)
	for _, s := range strings.Split(spec, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		op := strings.TrimRight(s[:len(s)-len(strings.TrimLeft(s, "<>=!~"))], " ")
		want := strings.TrimSpace(strings.TrimLeft(s, "<>=!~"))
		if strings.HasSuffix(want, ".*") {
			prefix := versionParts(strings.TrimSuffix(want, ".*"))
			match := len(pv) >= len(prefix) && versionCmp(pv[:len(prefix)], prefix) == 0
			if (op == "==" && !match) || (op == "!=" && match) {
				return false
			}
			continue
		}
		c := versionCmp(pv, versionParts(want))
		ok := true
		switch op {
		case ">=", "~=":
			ok = c >= 0
		case ">":
			ok = c > 0
		case "<=":
			ok = c <= 0
		case "<":
			ok = c < 0
		case "==":
			ok = c == 0
		case "!=":
			ok = c != 0
		}
		if !ok {
			return false
		}
	}
	return true
}

var torchRequiredRe = regexp.MustCompile(`PyTorch >= ([0-9][0-9.]*) is required`)

// measureJudgeSpec reads transformers' releases: the first whose wheel ships
// models/<mt>/ (releases ship a model from the one that adds it on), and from it on the newest
// whose Requires-Python python meets, with the torch its import_utils.py requires.
func measureJudgeSpec(mt, python string) (judgeSpec, error) {
	spec := judgeSpec{ModelType: mt, Python: python}
	b, err := judgeGet(judgePyPI + "/pypi/transformers/json")
	if err != nil {
		return spec, err
	}
	var idx struct {
		Releases map[string][]struct {
			Filename       string `json:"filename"`
			URL            string `json:"url"`
			RequiresPython string `json:"requires_python"`
		} `json:"releases"`
	}
	if err := json.Unmarshal(b, &idx); err != nil {
		return spec, err
	}
	var rel []judgeRelease
	for v, files := range idx.Releases {
		if !stableVersionRe.MatchString(v) {
			continue
		}
		for _, f := range files {
			if strings.HasSuffix(f.Filename, ".whl") {
				rel = append(rel, judgeRelease{version: v, url: f.URL, requiresPython: f.RequiresPython, parts: versionParts(v)})
				break
			}
		}
	}
	if len(rel) == 0 {
		return spec, fmt.Errorf("no transformers release with a wheel at %s", judgePyPI)
	}
	sort.Slice(rel, func(i, j int) bool { return versionCmp(rel[i].parts, rel[j].parts) < 0 })
	wheels := map[string]*zip.Reader{}
	// which wheels this search has read, in the order it read them: the search for the first
	// release shipping models/<mt>/ halves the release list, so the wheel it asks for next is a
	// different one each time it is run, and a failure naming only that one does not say what the
	// search needs. 12/07 the three runs of 11:54, 15:11 and 15:24 failed on transformers 5.26.0,
	// 4.55.1 and 4.37.0, each the next step of the same halving, none of them put on the machine.
	var read []string
	wheel := func(r judgeRelease) (*zip.Reader, error) {
		if z, ok := wheels[r.version]; ok {
			return z, nil
		}
		data, err := judgeGet(r.url)
		if err != nil {
			return nil, fmt.Errorf(judgeSearchFailedFmt, err, len(rel), judgeReadShown(read), judgeWheelDir())
		}
		read = append(read, r.version)
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, fmt.Errorf("transformers %s wheel: %v", r.version, err)
		}
		wheels[r.version] = z
		return z, nil
	}
	prefix := "transformers/models/" + mt + "/"
	ships := func(r judgeRelease) (bool, error) {
		// the names alone, from the end of the wheel, when the whole one is not already read:
		// a wheel is ~10 MB and this search reads about log2(252) = 8 of them only to ask whether
		// one directory is in it. 12/07 between 17:05 and 18:27 four attempts spent 9m33s each
		// fetching the whole first wheel of the search, and every one ran out of time in its body.
		if _, ok := wheels[r.version]; !ok {
			if names, err := zipNamesFromEnd(r.url); err == nil {
				for _, n := range names {
					if strings.HasPrefix(n, prefix) {
						return true, nil
					}
				}
				return false, nil
			}
		}
		z, err := wheel(r)
		if err != nil {
			return false, err
		}
		for _, f := range z.File {
			if strings.HasPrefix(f.Name, prefix) {
				return true, nil
			}
		}
		return false, nil
	}
	newest := rel[len(rel)-1]
	if ok, err := ships(newest); err != nil {
		return spec, err
	} else if !ok {
		return spec, fmt.Errorf("no transformers release ships models/%s/ (the newest, %s, does not)", mt, newest.version)
	}
	lo, hi := 0, len(rel)-1
	for lo < hi {
		mid := (lo + hi) / 2
		ok, err := ships(rel[mid])
		if err != nil {
			return spec, err
		}
		if ok {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	spec.FirstWithModel = rel[lo].version
	for i := len(rel) - 1; i >= lo; i-- {
		if pythonMeets(python, rel[i].requiresPython) {
			spec.Transformers, spec.RequiresPython = rel[i].version, rel[i].requiresPython
			z, err := wheel(rel[i])
			if err != nil {
				return spec, err
			}
			for _, f := range z.File {
				if f.Name == "transformers/utils/import_utils.py" {
					if rc, err := f.Open(); err == nil {
						src, _ := io.ReadAll(rc)
						rc.Close()
						if m := torchRequiredRe.FindSubmatch(src); m != nil {
							spec.Torch = string(m[1])
						}
					}
				}
			}
			return spec, nil
		}
	}
	return spec, fmt.Errorf("transformers %s on ship models/%s/, and none of them accepts python %s (the first requires %q)", spec.FirstWithModel, mt, python, rel[lo].requiresPython)
}

const (
	// %[1]v the failure, %[2]d the releases, %[3]s the wheels read so far, %[4]s where they may be put
	judgeSearchFailedFmt = "%[1]v (the search for the first release shipping the model's directory halves %[2]d releases, a wheel at a time: %[3]s; each wheel it reads may be put in %[4]s, where it is read instead of the network, and a wheel put there is read by every later search)"
	// %[1]s the versions
	judgeReadNoneFmt = "it had read none yet"
	// %[1]s the versions
	judgeReadSomeFmt = "it had read %[1]s"
)

// judgeReadShown: the wheels a search read, in order.
func judgeReadShown(read []string) string {
	if len(read) == 0 {
		return judgeReadNoneFmt
	}
	return fmt.Sprintf(judgeReadSomeFmt, strings.Join(read, ", "))
}

// judgeHome: where judge environments are kept (a variable for tests).
var judgeHome = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	return filepath.Join(home, ".einsteinOS", "judge")
}

// judgeTorchIndex: CPU builds of torch — the judge runs on the CPU, beside the GPU stack.
var judgeTorchIndex = "https://download.pytorch.org/whl/cpu"

// judgeRunFn runs one step of building or checking a judge environment with env (a variable
// for tests).
var judgeRunFn = func(env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), evalBuildTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	setProcGroup(cmd)
	cmd.Cancel = func() error { killProcGroup(cmd); return nil }
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		err = fmt.Errorf("killed after %v", evalBuildTimeout)
	}
	return string(out), err
}

// envWithoutProxy: env with the proxy variables removed, so a step goes directly.
func envWithoutProxy(env []string) []string {
	var out []string
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		switch strings.ToUpper(k) {
		case "ALL_PROXY", "HTTP_PROXY", "HTTPS_PROXY":
			continue
		}
		out = append(out, e)
	}
	return out
}

// judgePipEnv: env without this machine's pip settings — its pip.conf (PIP_CONFIG_FILE is
// /dev/null) and every PIP_ variable — so the judge's pip takes the index its arguments name.
// 11/23 this machine's pip read the Tsinghua mirror through the SOCKS proxy, which gave 32750
// bytes in 3 minutes, while pypi.org and files.pythonhosted.org answered directly in seconds.
func judgeEnviron(env []string) []string {
	var out []string
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		switch k {
		case "PYTHONPATH", "PYTHONHOME", "PYTHONSTARTUP", "PYTHONUSERBASE", "PYTHONNOUSERSITE":
			continue
		}
		out = append(out, e)
	}
	return append(out, "PYTHONNOUSERSITE=1")
}

func judgePipEnv(env []string) []string {
	var out []string
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(strings.ToUpper(k), "PIP_") {
			continue
		}
		out = append(out, e)
	}
	out = append(out, "PIP_CONFIG_FILE="+os.DevNull)
	// what pip downloads — torch's CPU build from its own index, the wheels judgeGet never reads —
	// is cached on the disk that outlives the machine, as judgeWheelDir is: 12/07 a2c4a1f8 had to
	// fetch again what 58e31738 had fetched before it went down
	if d := crashDir(); d != "" {
		out = append(out, "PIP_CACHE_DIR="+filepath.Join(d, "judge_pip_cache"))
	}
	return out
}

// judgeStep runs one network step directly, then with the machine's proxy in its environment,
// never with this machine's pip settings.
func judgeStep(name string, args ...string) error {
	envs := [][]string{judgePipEnv(judgeEnviron(envWithoutProxy(os.Environ())))}
	if refProxy() != "" {
		envs = append(envs, judgePipEnv(judgeEnviron(os.Environ())))
	}
	var errs []string
	for i, env := range envs {
		out, err := judgeRunFn(env, name, args...)
		if err == nil {
			return nil
		}
		route := "directly"
		if i > 0 {
			route = "with the proxy"
		}
		errs = append(errs, fmt.Sprintf("%s: %v: %s", route, err, tailText(out, 400)))
	}
	return fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), strings.Join(errs, "; "))
}

// judgeCheckScript prints the versions it runs with; exit 4 when transformers has no such class.
const judgeCheckScript = `import sys, transformers, torch
print("transformers %s torch %s" % (transformers.__version__, torch.__version__))
sys.exit(0 if hasattr(transformers, sys.argv[1]) else 4)`

// buildJudgeEnv: a venv of the judge's own under judgeHome — never the system python's
// packages, where the GPU stack's torch (2.1 on cc-1c97a71e) has to stay as it is — with CPU
// torch at least spec.Torch and transformers spec.Transformers; built once, reused while it
// still loads arch. It returns the venv's python and what it runs with.
func buildJudgeEnv(spec judgeSpec, arch string) (python, versions string, err error) {
	dir := filepath.Join(judgeHome(), fmt.Sprintf("transformers-%s-torch-%s-py%s", spec.Transformers, spec.Torch, spec.Python))
	python = filepath.Join(dir, "bin", "python")
	marker := filepath.Join(dir, "einsteinos_judge.json")
	check := func() (string, error) {
		out, err := judgeRunFn(judgeEnviron(os.Environ()), python, "-c", judgeCheckScript, arch)
		lines := strings.Split(strings.TrimSpace(out), "\n")
		return lines[len(lines)-1], err
	}
	if fileExists(marker) {
		if v, err := check(); err == nil {
			return python, v, nil
		}
	}
	os.MkdirAll(judgeHome(), 0o755)
	if out, err := judgeRunFn(judgeEnviron(os.Environ()), "python3", "-m", "venv", "--clear", dir); err != nil {
		return "", "", fmt.Errorf("python3 -m venv: %v: %s", err, tailText(out, 400))
	}
	torch := "torch"
	if spec.Torch != "" {
		torch = "torch>=" + spec.Torch
	}
	// pysocks: pip reaches a socks proxy (the machine's is socks5, setup_proxy.sh) only with it
	// what was put in judgeWheelDir by hand is found there first
	links := []string{}
	if ents, err := os.ReadDir(judgeWheelDir()); err == nil && len(ents) > 0 {
		links = []string{"--find-links", judgeWheelDir()}
	}
	pip := func(args ...string) error {
		return judgeStep(python, append(append([]string{"-m", "pip", "install", "-q"}, links...), args...)...)
	}
	// the index each step takes is named, PyPI's own (judgePyPI) where it is not torch's
	pypi := judgePyPI + "/simple"
	if err := pip("--index-url", pypi, "--upgrade", "pip", "pysocks"); err != nil {
		return "", "", err
	}
	if err := pip("--index-url", judgeTorchIndex, torch); err != nil {
		return "", "", err
	}
	if err := pip("--index-url", pypi, "transformers=="+spec.Transformers, "safetensors", "accelerate"); err != nil {
		return "", "", err
	}
	v, err := check()
	if err != nil {
		return "", "", fmt.Errorf("the judge environment does not load %s: %v: %s", arch, err, v)
	}
	b, _ := json.MarshalIndent(map[string]any{"spec": spec, "arch": arch, "runs_with": v}, "", "  ")
	os.WriteFile(marker, b, 0o644)
	return python, v, nil
}

// judgeSpecFor: measureJudgeSpec, kept beside the environments — the next judge of the same
// model type on the same python reads it instead of downloading the wheels again (five, 22 s
// against PyPI on 11/20).
func judgeSpecFor(mt, python string) (judgeSpec, error) {
	path := filepath.Join(judgeHome(), fmt.Sprintf("spec-%s-py%s.json", mt, python))
	if b, err := os.ReadFile(path); err == nil {
		var s judgeSpec
		if json.Unmarshal(b, &s) == nil && s.Transformers != "" {
			return s, nil
		}
	}
	s, err := measureJudgeSpec(mt, python)
	if err != nil {
		return s, err
	}
	os.MkdirAll(judgeHome(), 0o755)
	b, _ := json.MarshalIndent(s, "", "  ")
	os.WriteFile(path, b, 0o644)
	return s, nil
}

// zipEndBytes: how much of a zip's end is read for its central directory — its entry names.
const zipEndBytes = 512 << 10

// zipNamesFromEnd: the names in the zip at u, read from its last zipEndBytes by Range, without
// fetching the whole file; an error when the range cannot be fetched or holds no whole central
// directory (a zip whose directory is longer than that, or a server answering no Range).
func zipNamesFromEnd(u string) ([]string, error) {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=-%d", zipEndBytes))
	var errs []string
	for _, proxy := range refFetchRoutes() {
		tr := &http.Transport{}
		if proxy != "" {
			if pu, err := url.Parse(proxy); err == nil {
				tr.Proxy = http.ProxyURL(pu)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), judgeHTTPTimeout)
		r := req.Clone(ctx)
		resp, err := (&http.Client{Transport: tr}).Do(r)
		if err != nil {
			cancel()
			errs = append(errs, fmt.Sprintf("%s: %v", refRouteName(proxy), err))
			continue
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		if err != nil || resp.StatusCode != http.StatusPartialContent {
			errs = append(errs, fmt.Sprintf("%s: HTTP %d %v", refRouteName(proxy), resp.StatusCode, err))
			continue
		}
		total, from, err := contentRange(resp.Header.Get("Content-Range"))
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", refRouteName(proxy), err))
			continue
		}
		names, err := zipNamesIn(b, total, from)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", refRouteName(proxy), err))
			continue
		}
		return names, nil
	}
	return nil, errors.New(strings.Join(errs, "; "))
}

var contentRangeRe = regexp.MustCompile(`^bytes (\d+)-(\d+)/(\d+)$`)

// contentRange: the whole file's length and where the part begins.
func contentRange(h string) (total, from int64, err error) {
	m := contentRangeRe.FindStringSubmatch(strings.TrimSpace(h))
	if m == nil {
		return 0, 0, fmt.Errorf("Content-Range %q", h)
	}
	from, _ = strconv.ParseInt(m[1], 10, 64)
	total, _ = strconv.ParseInt(m[3], 10, 64)
	return total, from, nil
}

// zipNamesIn: the names of the zip whose last bytes are tail, the whole file being total bytes
// long and tail beginning at from; an error when the central directory is not wholly in tail.
func zipNamesIn(tail []byte, total, from int64) ([]string, error) {
	if from == 0 {
		z, err := zip.NewReader(bytes.NewReader(tail), int64(len(tail)))
		if err != nil {
			return nil, err
		}
		return zipNames(z), nil
	}
	// the reader is given the whole length, with zeros where the file's head is not read: it
	// reads the end record and the central directory, both in the tail, and no entry's data
	whole := make([]byte, total)
	copy(whole[from:], tail)
	z, err := zip.NewReader(bytes.NewReader(whole), total)
	if err != nil {
		return nil, err
	}
	names := zipNames(z)
	if len(names) == 0 {
		return nil, errors.New("no name in the zip's central directory")
	}
	return names, nil
}

func zipNames(z *zip.Reader) []string {
	out := make([]string, 0, len(z.File))
	for _, f := range z.File {
		out = append(out, f.Name)
	}
	return out
}
