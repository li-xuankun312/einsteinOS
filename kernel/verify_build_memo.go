package kernel

// verify_build_memo.go — a build whose inputs did not change is not run again.
//
// 11/22 the integration unit's build.sh starts with rm -rf build/ and compiles every source
// with clang in a loop, and every verification spent 6m26s in it — the ones that changed only
// pytools/e2e_infer.py, which it does not read, as much as the others; the build directory of
// the last verification put back (verify_build_keep.go) was the first thing it removed. So the
// build runs under the launch probe with EINSTEINOS_PROBE_FILES=1, which records every file its
// processes open to read or to write and every directory they list. The next verification of
// the unit whose build.sh, environment, files read and directories listed are what they were
// gets the files that build wrote put back and its record (exit, output, process trace) instead
// of a run; a pass on it is verified again from nothing before it counts (devVerifyOnly).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// buildMemo: what a build of the unit read and wrote, and what it gave.
type buildMemo struct {
	Key    string            `json:"key"`    // build.sh's content and the environment
	Inputs map[string]string `json:"inputs"` // workspace file -> sha256
	Dirs   map[string]string `json:"dirs"`   // workspace directory -> its entries' names, hashed
	// DirNames: workspace directory -> its entries' names, as Dirs hashed them — what a directory
	// listed again has that it did not, or lacks, is said by name
	DirNames map[string][]string `json:"dir_names,omitempty"`
	// DirMade: workspace directory -> the names in it the build made, modified at or after it began
	// though its trace did not see them written — left out of DirNames, and of the listing it is
	// compared with
	DirMade map[string][]string `json:"dir_made,omitempty"`
	// DirKinds: workspace directory -> the extensions of the files the build read in it; its
	// listing is compared among the names of those kinds alone
	DirKinds map[string][]string `json:"dir_kinds,omitempty"`
	// Outside: what the build wrote outside the workspace and its TMPDIR (outsideWrites), for a
	// verification that reuses the build
	Outside []string         `json:"outside,omitempty"`
	Outputs []string         `json:"outputs"` // files it wrote that were there after it: "ws:" + relative path, or an absolute path
	Exit    int              `json:"exit"`
	Out     string           `json:"out"`
	Trace   ProcTrace        `json:"trace"`
	NoTool  NoToolchainBuild `json:"no_toolchain"`
}

func buildMemoDir(unitID string) string { return filepath.Join(verifyKeepRoot(), unitID, "memo") }

// buildMemoKey: what a build depends on besides the files it reads.
func buildMemoKey(ws, build, env string) string {
	h := sha256.New()
	b, _ := os.ReadFile(filepath.Join(ws, filepath.FromSlash(build)))
	h.Write(b)
	h.Write([]byte("\x00" + env))
	return hex.EncodeToString(h.Sum(nil))
}

// dirListing: the names in dir, hashed.
func dirListing(dir string) string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	h := sha256.Sum256([]byte(strings.Join(names, "\x00")))
	return hex.EncodeToString(h[:])
}

// builtPaths: the files a build wrote and every directory above them, as absolute paths — the
// entries a directory listing leaves out, since the build made them and they are not what it
// listed. 11/30 08:22:36 the integration unit's build ran again for 7m6s, none of the files it
// read changed and 13 directories it listed (src/ src/prefill/ tests/ …) said to have other
// entries than when it last ran.
func builtPaths(paths []string) map[string]bool {
	out := map[string]bool{}
	for _, p := range paths {
		for p != "/" && p != "." && p != "" && !out[p] {
			out[p] = true
			p = filepath.Dir(p)
		}
	}
	return out
}

// dirNamesBut: the names dirListingBut hashes.
func dirNamesBut(dir string, built map[string]bool) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	abs, _ := filepath.Abs(dir)
	var names []string
	for _, e := range ents {
		if !built[filepath.Join(abs, e.Name())] {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

// dirListingBut: dirListing of dir with the names whose paths are in built left out.
func dirListingBut(dir string, built map[string]bool) string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	abs, _ := filepath.Abs(dir)
	var names []string
	for _, e := range ents {
		if built[filepath.Join(abs, e.Name())] {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	h := sha256.Sum256([]byte(strings.Join(names, "\x00")))
	return hex.EncodeToString(h[:])
}

// inWS: p relative to ws, when it is in it.
func inWS(ws, p string) (string, bool) {
	root, _ := filepath.Abs(ws)
	if p == root {
		return ".", true
	}
	if strings.HasPrefix(p, root+"/") {
		return filepath.ToSlash(strings.TrimPrefix(p, root+"/")), true
	}
	return "", false
}

// memoFromBuild records what the build that just ran in ws read and wrote (pl) and gave.
func memoFromBuild(ws, key string, pl probeLog, exit int, out string, trace ProcTrace, nt NoToolchainBuild, began time.Time) buildMemo {
	m := buildMemo{Key: key, Inputs: map[string]string{}, Dirs: map[string]string{}, Exit: exit, Out: out, Trace: trace, NoTool: nt}
	wrote := map[string]bool{}
	for p := range pl.Wrote {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && !strings.HasPrefix(p, "/dev/") && !strings.HasPrefix(p, "/proc/") {
			wrote[p] = true
			if rel, ok := inWS(ws, p); ok {
				m.Outputs = append(m.Outputs, "ws:"+rel)
			} else {
				m.Outputs = append(m.Outputs, p)
			}
		}
	}
	sort.Strings(m.Outputs)
	for p := range pl.Read {
		rel, ok := inWS(ws, p)
		if !ok || wrote[p] {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			m.Inputs[rel] = fileSHA(p)
		}
	}
	var outs []string
	for p := range wrote {
		outs = append(outs, p)
	}
	built := builtPaths(outs)
	m.DirNames, m.DirMade, m.DirKinds = map[string][]string{}, map[string][]string{}, map[string][]string{}
	kinds := map[string]map[string]bool{}
	for rel := range m.Inputs {
		d := path.Dir(rel)
		if kinds[d] == nil {
			kinds[d] = map[string]bool{}
		}
		kinds[d][path.Ext(rel)] = true
	}
	for p := range pl.Listed {
		if rel, ok := inWS(ws, filepath.Clean(p)); ok {
			names, made := dirNamesMadeSince(p, built, began)
			if k := kinds[rel]; len(k) > 0 {
				for e := range k {
					m.DirKinds[rel] = append(m.DirKinds[rel], e)
				}
				sort.Strings(m.DirKinds[rel])
				names = ofKinds(names, m.DirKinds[rel])
			}
			m.Dirs[rel] = hashNames(names)
			m.DirNames[rel] = names
			if len(made) > 0 {
				m.DirMade[rel] = made
			}
		}
	}
	return m
}

// dirNamesMadeSince: dirNamesBut of dir, and apart from them the names whose entries were modified
// at or after began — what the build made there that its trace did not see it write. 12/15 11:06:03
// ucc74f228b9's build.sh ran again and 13 directories it listed were said to have other entries:
// src/ [-ilu_embed_codes.bc -ilu_f16_decode_bf16.bc … 19 more], src/prefill/ [-gemm.bc
// -kernels.bc], tests/ [-dbg_router.bc …] — the bitcode its compiles leave beside their sources,
// there after the last build and not in the workspace the next verification took.
func dirNamesMadeSince(dir string, built map[string]bool, began time.Time) (names, made []string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	abs, _ := filepath.Abs(dir)
	for _, e := range ents {
		if built[filepath.Join(abs, e.Name())] {
			continue
		}
		if !began.IsZero() {
			if info, err := e.Info(); err == nil && !info.ModTime().Before(began) {
				made = append(made, e.Name())
				continue
			}
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	sort.Strings(made)
	return names, made
}

func hashNames(names []string) string {
	h := sha256.Sum256([]byte(strings.Join(names, "\x00")))
	return hex.EncodeToString(h[:])
}

// ofKinds: the names whose extension is one of kinds. A directory the build listed is compared among
// the names of the kinds of files it read there: 12/15 13:10:32, after its 13:08:33 build,
// ucc74f228b9's build.sh ran again, 13 directories it listed said to have other entries — src/
// [-ilu_embed_codes.bc … 19 more], src/prefill/ [-gemm.bc -kernels.bc], tests/ [-dbg_router.bc …]
// — the bitcode there when the build began and gone when the next verification took the
// workspace, where the build read .cu, .cpp and .h files in those directories and no .bc.
func ofKinds(names, kinds []string) []string {
	k := map[string]bool{}
	for _, e := range kinds {
		k[e] = true
	}
	var out []string
	for _, n := range names {
		if k[path.Ext(n)] {
			out = append(out, n)
		}
	}
	return out
}

// without: names with those in drop left out.
func without(names, drop []string) []string {
	if len(drop) == 0 {
		return names
	}
	d := map[string]bool{}
	for _, n := range drop {
		d[n] = true
	}
	var out []string
	for _, n := range names {
		if !d[n] {
			out = append(out, n)
		}
	}
	return out
}

// dirNamesDiff: the names now has and was lacks ("+name") and was has and now lacks ("-name"), at
// most dirNamesShown. 12/15 09:32, 09:42 and 09:52 uf9f69c2c43's build.sh ran again for 6m20s each
// time, none of the files it read changed and 13 directories it listed (src/ src/prefill/ tests/ …)
// said to have other entries, with nothing saying which.
func dirNamesDiff(was, now []string) string {
	in := map[string]bool{}
	for _, n := range was {
		in[n] = true
	}
	var d []string
	seen := map[string]bool{}
	for _, n := range now {
		seen[n] = true
		if !in[n] {
			d = append(d, "+"+n)
		}
	}
	for _, n := range was {
		if !seen[n] {
			d = append(d, "-"+n)
		}
	}
	if len(d) > dirNamesShown {
		d = append(d[:dirNamesShown], fmt.Sprintf("… %d more", len(d)-dirNamesShown))
	}
	return strings.Join(d, " ")
}

const dirNamesShown = 4

// memoChanged: what of ws, as the build would see it, is not what the memo's build saw — at
// most memoChangedMax of each kind, with how many there are; none when it is the same.
func (m buildMemo) memoChanged(ws, key string) []string {
	var out []string
	if m.Key != key {
		out = append(out, "build.sh or its environment")
	}
	if len(m.Inputs) == 0 {
		out = append(out, "no file read was recorded")
	}
	var files, dirs []string
	for rel, sha := range m.Inputs {
		if fileSHA(filepath.Join(ws, filepath.FromSlash(rel))) != sha {
			files = append(files, rel)
		}
	}
	var outs []string
	for _, o := range m.Outputs {
		if p, err := filepath.Abs(outputPath(ws, o)); err == nil {
			outs = append(outs, p)
		}
	}
	built := builtPaths(outs)
	for rel, l := range m.Dirs {
		dir := filepath.Join(ws, filepath.FromSlash(rel))
		now := without(dirNamesBut(dir, built), m.DirMade[rel])
		if k := m.DirKinds[rel]; len(k) > 0 {
			now = ofKinds(now, k)
		}
		if hashNames(now) != l {
			name := rel + "/"
			if was, ok := m.DirNames[rel]; ok {
				name += " [" + dirNamesDiff(was, now) + "]"
			}
			dirs = append(dirs, name)
		}
	}
	sort.Strings(files)
	sort.Strings(dirs)
	some := func(kind string, l []string) {
		if len(l) == 0 {
			return
		}
		shown := l
		if len(shown) > memoChangedMax {
			shown = shown[:memoChangedMax]
		}
		out = append(out, fmt.Sprintf("%d %s (%s)", len(l), kind, strings.Join(shown, " ")))
	}
	some("file(s) it read changed", files)
	some("director(ies) it listed have other entries", dirs)
	return out
}

// memoChangedMax: how many changed files, or directories, a miss names.
const memoChangedMax = 5

func memoCopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, _ := in.Stat()
	os.MkdirAll(filepath.Dir(dst), 0o755)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, st.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// outputPath: where output o of the memo is, for a build in ws.
func outputPath(ws, o string) string {
	if rel, ok := strings.CutPrefix(o, "ws:"); ok {
		return filepath.Join(ws, filepath.FromSlash(rel))
	}
	return o
}

// storedOutput: where output o is kept.
func storedOutput(unitID, o string) string {
	if rel, ok := strings.CutPrefix(o, "ws:"); ok {
		return filepath.Join(buildMemoDir(unitID), "ws", filepath.FromSlash(rel))
	}
	return filepath.Join(buildMemoDir(unitID), "abs", o)
}

// saveBuildMemo keeps m and copies of the files the build wrote.
func saveBuildMemo(unitID, ws string, m buildMemo) error {
	dir := buildMemoDir(unitID)
	os.RemoveAll(dir)
	for _, o := range m.Outputs {
		if err := memoCopyFile(outputPath(ws, o), storedOutput(unitID, o)); err != nil {
			os.RemoveAll(dir)
			return err
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	os.MkdirAll(dir, 0o755)
	return os.WriteFile(filepath.Join(dir, "memo.json"), b, 0o644)
}

// reuseBuildMemo: when the unit's last build saw what a build in ws would, its outputs are put
// back and its record returned; else what changed (nothing when no build was kept).
func reuseBuildMemo(unitID, ws, key string) (buildMemo, bool, []string) {
	var m buildMemo
	b, err := os.ReadFile(filepath.Join(buildMemoDir(unitID), "memo.json"))
	if err != nil || json.Unmarshal(b, &m) != nil {
		return buildMemo{}, false, nil
	}
	if changed := m.memoChanged(ws, key); len(changed) > 0 {
		return buildMemo{}, false, changed
	}
	for _, o := range m.Outputs {
		if err := memoCopyFile(storedOutput(unitID, o), outputPath(ws, o)); err != nil {
			return buildMemo{}, false, []string{"a kept output could not be put back: " + err.Error()}
		}
	}
	return m, true, nil
}
