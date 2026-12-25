package kernel

// eval_direction.go — the directions an integration unit's end-to-end runs have taken.
//
// A direction is what the run's processes measurably were: the programs that read the model's
// weights or launched ported kernels, each with whether it is the port's — named by its path
// in the workspace (or its absolute path outside it), an interpreter by the file it runs.
// What a conversation says it is doing plays no part. 11/21 08:44-14:07 the integration unit
// went from "python3 - (heredoc) + vllm" to "pytools/e2e_weights.py + build/e2e_all_check +
// each unit's parity binary": two directions, spending the same four attempts.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DirectionStat is one direction of a unit's end-to-end runs.
type DirectionStat struct {
	Key           string    `json:"key"`
	FirstAt       time.Time `json:"first_at"`
	LastAt        time.Time `json:"last_at"`
	Verifications int       `json:"verifications"`
	LastGate      string    `json:"last_gate,omitempty"`
	// Budget: the verifications the direction is given — directionLength when it first
	// appears, directionLength more at each meaningful progress (directionProgress)
	Budget int `json:"budget"`
	// the direction's best of the measures only real work raises: the most of the model's
	// bytes its runner took in (per mille), the units whose kernels that runner launched
	// itself, the generated tokens agreeing with the model's own implementation
	BestTookPermille int `json:"best_took_permille"`
	BestUnits        int `json:"best_units"`
	BestTokens       int `json:"best_tokens"`
	// BestTokensAt: when a run of the direction first agreed on BestTokens
	BestTokensAt time.Time `json:"best_tokens_at,omitempty"`
	BestGroups   int       `json:"best_groups,omitempty"`
	BestRank     int       `json:"best_rank,omitempty"`
	RankReopened bool      `json:"rank_reopened,omitempty"`
	// Last: what this direction's last run measured, and whether one has been measured — a
	// direction a later name measures just alike is that direction renamed (sameMeasured)
	Last         DirectionMeasure `json:"last,omitempty"`
	LastMeasured bool             `json:"last_measured,omitempty"`
	BestPortRank int              `json:"best_port_rank,omitempty"`
	BestPortGap  float64          `json:"best_port_gap,omitempty"`
	BestHidden   int              `json:"best_hidden,omitempty"`
	HiddenSeen   bool             `json:"hidden_seen,omitempty"`
	// BestModules: the most modules, inside the first layer apart at BestHidden, the port gave
	// within hiddenApartShare of the implementation's before the first it gave apart
	BestModules int `json:"best_modules,omitempty"`
	// BestRate: the fastest the kernel measured a run of the direction at BestTokens
	BestRate float64 `json:"best_rate,omitempty"`
	// BestRateCounted: BestRate was measured with the launches at the runner's token lines
	// counted; a rate so measured takes the place of one that was not at the same tokens, faster
	// or not. 12/17 16:11:45 uintegratione5509707730d's BestRate was 102830.62 tok/s, timed over
	// the 0.61 ms build/generate_model took to print 64 lines after generating them, and no
	// later rate below it would have taken its place
	BestRateCounted bool `json:"best_rate_counted,omitempty"`
	ModulesSeen     bool `json:"modules_seen,omitempty"`
	// ModulesOffered: the verifications whose gate text gave the implementation's modules inside
	// the first layer apart; ModulesReopened: whether the direction was reopened for them
	ModulesOffered  int  `json:"modules_offered,omitempty"`
	ModulesReopened bool `json:"modules_reopened,omitempty"`
	// PortHidden: what its runner's own "hidden:" line gave at generated token 0 in the last run
	// of it that was evaluated
	PortHidden []HiddenValue `json:"port_hidden,omitempty"`
	// ClosedAt: when the direction used its budget with no meaningful progress; a run in a
	// closed direction is not evaluated again
	ClosedAt time.Time `json:"closed_at,omitempty"`
}

// DirectionMeasure: what one run measured of the three.
type DirectionMeasure struct {
	TookPermille, Units, UnitsOf, Tokens int
	Groups, GroupsOf                     int
	Rank                                 int
	PortRank                             int
	PortGap                              float64
	Hidden                               int
	HiddenMeasured                       bool
	Modules                              int
	ModulesMeasured                      bool
	ModulesOffered                       bool
	// Rate: the tok/s the kernel measured for the runner's generated tokens, 0 when none
	Rate float64
	// RateCounted: Rate was measured with the kernel launches at the runner's token lines counted
	// (EvalBenchRun.RateCounted)
	RateCounted bool
}

// directionRateTakes: the run's rate takes the place of the direction's fastest — faster, or
// measured with the launches at the runner's token lines counted where the fastest was not.
func directionRateTakes(m DirectionMeasure, d *DirectionStat) bool {
	if m.Rate <= 0 {
		return false
	}
	if m.RateCounted && !d.BestRateCounted {
		return true
	}
	return m.RateCounted == d.BestRateCounted && m.Rate > d.BestRate
}

// directionLength: the verifications a direction is given at first and at each meaningful
// progress — the .format argument EINSTEINOS_DIRECTION_LENGTH (3 when it is not set).
var directionLength = func() int {
	if n, err := strconv.Atoi(os.Getenv("EINSTEINOS_DIRECTION_LENGTH")); err == nil && n > 0 {
		return n
	}
	return 3
}

// measureDirection: the run's three measures — its runner is the port's process that took in
// the most of the model's bytes; the units are those (of perUnit) whose kernels that process
// launched itself; the tokens are those agreeing with the model's own implementation.
func measureDirection(br EvalBenchRun, perUnit map[string][]string, tokens int) DirectionMeasure {
	m := DirectionMeasure{Tokens: tokens, UnitsOf: len(perUnit), Rate: e2eRateOf(br), RateCounted: br.RateCounted}
	var runner *E2ELoader
	for i, l := range br.Loaders {
		if l.Port && (runner == nil || l.TookBytes > runner.TookBytes) {
			runner = &br.Loaders[i]
		}
	}
	if runner == nil {
		return m
	}
	if br.ModelBytes > 0 {
		m.TookPermille = int(runner.TookBytes * 1000 / br.ModelBytes)
		if m.TookPermille > 1000 {
			m.TookPermille = 1000
		}
	}
	var units []string
	for u := range perUnit {
		units = append(units, u)
	}
	m.Units = len(units) - len(missingUnits(*runner, units, perUnit))
	m.GroupsOf = len(br.RunnerGroups)
	m.Groups = m.GroupsOf - len(missingGroups(*runner, br.RunnerGroups))
	return m
}

// DirectionBook: every direction a unit's end-to-end runs took, by key.
type DirectionBook struct {
	Unit string                    `json:"unit"`
	Dirs map[string]*DirectionStat `json:"dirs"`
}

func directionBookPath(unitID string) string {
	return filepath.Join(".einsteinOS", "eval", "directions", unitID+".json")
}

// loadDirections reads unitID's book from the state branch's directory (empty when none).
func loadDirections(dir, unitID string) *DirectionBook {
	b := &DirectionBook{Unit: unitID, Dirs: map[string]*DirectionStat{}}
	if raw, err := os.ReadFile(filepath.Join(dir, directionBookPath(unitID))); err == nil {
		_ = json.Unmarshal(raw, b)
		if b.Dirs == nil {
			b.Dirs = map[string]*DirectionStat{}
		}
	}
	for key, d := range b.Dirs {
		closedAt := d.ClosedAt
		if d.reopenForRank() {
			log.Printf(directionReopenedFmt, unitID, key, closedAt.UTC().Format("01/02 15:04"), directionLength())
		} else if d.reopenForModules() {
			log.Printf(directionModulesReopenedFmt, unitID, key, closedAt.UTC().Format("01/02 15:04"), d.ModulesOffered, directionLength())
		}
	}
	return b
}

// writeDirections writes the book into the state branch's directory.
func writeDirections(dir string, b *DirectionBook) error {
	p := filepath.Join(dir, directionBookPath(b.Unit))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(b, "", "  ")
	return os.WriteFile(p, raw, 0o644)
}

// storeDirections commits the book on the state branch and pushes it.
func storeDirections(devRepo string, b *DirectionBook) error {
	dir, err := evalStateDir(devRepo)
	if err != nil {
		return err
	}
	if err := writeDirections(dir, b); err != nil {
		return err
	}
	GitCommit(dir, fmt.Sprintf("eval: directions of %s", b.Unit))
	return devGitPush(dir, devRepo, devStateBranch, 20)
}

// interpreterRe: executables that run a file given them (the direction names the file).
var interpreterRe = regexp.MustCompile(`^(python[0-9.]*|bash|sh|dash|perl|ruby|node)$`)

// directionProgram: how a process of the run is named in a direction — the file an interpreter
// runs, else its executable; a path in the workspace relative to it; "port" or "other".
func directionProgram(ws string, l E2ELoader) string {
	root, _ := filepath.Abs(ws)
	rel := func(p string) string {
		if root != "" && strings.HasPrefix(p, root+"/") {
			return strings.TrimPrefix(p, root+"/")
		}
		return p
	}
	name := rel(l.Exe)
	if f := strings.Fields(l.Cmdline); len(f) > 1 && interpreterRe.MatchString(filepath.Base(l.Exe)) {
		name = filepath.Base(l.Exe) + " " + rel(f[1])
	}
	kind := "other"
	if l.Port {
		kind = "port"
	}
	return name + " [" + kind + "]"
}

// directionKey: the run's direction — the program of the process that runs the model: the
// runner (e2eRunner), else the process that took in the most of the model (a port's first, then
// a program the port built, then the one that launched the most ported kernels, then the longest
// seen), named by
// directionProgram. 11/22 18:42 one more script that opened the weight files
// (pytools/e2e_port_check.py, 2.7 s) beside pytools/e2e_infer.py, whose direction had closed at
// 18:11, was a new direction with a new budget: the processes that read the model were the key.
// A unit's parity binary, a helper reading the files, a script renamed around the same runner
// are the same direction.
func directionKey(ws string, br EvalBenchRun, perUnit map[string][]string) string {
	l, ok := directionLoader(ws, br, perUnit)
	if !ok {
		return "(no process read the model)"
	}
	return directionProgram(ws, l)
}

// directionLoader: the process a run's direction is named by — its runner, or without one the
// process that took in the most of the model.
func directionLoader(ws string, br EvalBenchRun, perUnit map[string][]string) (E2ELoader, bool) {
	if r, ok := e2eRunner(br, perUnit); ok {
		return r, true
	}
	var best E2ELoader
	found := false
	better := func(a, b E2ELoader) bool {
		// two processes that each took in the model are equal in it: 11/28 python's reads and
		// mappings of the same files summed past build/e2e_all_check's
		ta, tb := tookTheModel(a, br.ModelBytes), tookTheModel(b, br.ModelBytes)
		if ta != tb {
			return ta
		}
		if !ta && a.TookBytes != b.TookBytes {
			return a.TookBytes > b.TookBytes
		}
		if a.Port != b.Port {
			return a.Port
		}
		// a program the port built before an interpreter running a file of it: 11/28 04:41:02
		// build/e2e_all_check took in 66.97 GiB of the model's 66.97 GiB and launched ported kernels
		// itself, and the run was named python3.10 pytools/e2e_infer.py, closed since 11/22 18:11,
		// and not evaluated
		if a.Built != b.Built {
			return a.Built
		}
		// one that launched ported kernels before one that launched none: 11/28 3255b0f9 wrote
		// pytools/e2e_loader.py, read()ing all 26 shards so its reads reach 90% of the model, "a new
		// [port] process to open a fresh direction"
		if ka, kb := len(a.PortKernels) > 0, len(b.PortKernels) > 0; ka != kb {
			return ka
		}
		if a.TookBytes != b.TookBytes {
			return a.TookBytes > b.TookBytes
		}
		if len(a.PortKernels) != len(b.PortKernels) {
			return len(a.PortKernels) > len(b.PortKernels)
		}
		if a.Seconds != b.Seconds {
			return a.Seconds > b.Seconds
		}
		return directionProgram(ws, a) < directionProgram(ws, b)
	}
	for _, l := range br.Loaders {
		if l.Weights == 0 && len(l.Derived) == 0 {
			continue
		}
		if !found || better(l, best) {
			best, found = l, true
		}
	}
	return best, found
}

// noteDirection counts one verification of the run in direction key and returns its record
// and whether the run made meaningful progress in it: one of the three measures above the
// direction's own best so far (a gate further on is none — 11/21 12:28 loader_not_port gave
// way to partial_model by copying 64 elements of each shard). Progress gives the direction
// directionLength more verifications; a direction's first run sets its bests.
func (b *DirectionBook) noteDirection(key, gate string, at time.Time, m DirectionMeasure) (*DirectionStat, bool) {
	d := b.Dirs[key]
	first := d == nil
	if first {
		// a direction whose first run measures exactly what a spent direction's runs measured is
		// that direction under another name: it goes on with what is left of that budget, not a
		// new one. 12/07 src/driver/generate_cli.cpp spent its 3 verifications by 20:08 on 100% of
		// the model, 5 of 5 units, 27 of 27 groups, 0 tokens and the implementation ranking the
		// port's token 12515 with 1 hidden state agreeing; at 20:42 a conversation wrote
		// src/driver/generate_e2e.cpp, and build/generate_e2e measured the same at 22:08 as
		// verification 1 of 3 of a new direction.
		if spent := b.sameMeasured(key, gate, m); spent != nil {
			log.Printf("eval: %s measures what %s did, %s: it goes on as that direction", key, spent.Key, directionMeasureText(m))
			spent.LastAt = at
			return b.noteDirection(spent.Key, gate, at, m)
		}
		d = &DirectionStat{Key: key, FirstAt: at, Budget: directionLength()}
		b.Dirs[key] = d
	}
	if !first && !d.ClosedAt.IsZero() && gateOutsideUnit(d.LastGate) {
		d.ClosedAt, d.Verifications = time.Time{}, max(d.Verifications-1, 0)
	}
	d.LastAt, d.LastGate = at, gate
	// a gate outside the unit — the judge's environment, the toolchain, Axle, nothing to be
	// compared with — measured this machine, not the direction: it spends none of the budget, and
	// what the run did reach still counts toward the direction's bests. 12/07 15:24:59 the run of
	// src/driver/generate_cli.cpp took in 100% of the model, launched the kernels of 5 of 5 units
	// and one for each of the 27 tensor groups, and generated 8 tokens, and
	// integration_reference_impl_missing kept every one of those out of its bests but three.
	if gateOutsideUnit(gate) {
		if m.Tokens > d.BestTokens || m.Tokens == d.BestTokens && directionRateTakes(m, d) {
			d.BestRate, d.BestRateCounted = m.Rate, m.RateCounted
		}
		d.BestTookPermille = max(d.BestTookPermille, m.TookPermille)
		d.BestUnits = max(d.BestUnits, m.Units)
		d.BestGroups = max(d.BestGroups, m.Groups)
		if m.Tokens > d.BestTokens {
			d.BestTokensAt = at
		}
		d.BestTokens = max(d.BestTokens, m.Tokens)
		return d, false
	}
	d.Verifications++
	if m.ModulesOffered {
		d.ModulesOffered++
	}
	if directionMeasuredEnough(m) {
		d.Last, d.LastMeasured = m, true
	}
	rankBetter := m.Rank > 0 && m.Tokens == d.BestTokens && d.BestRank > 0 && m.Rank < d.BestRank
	samePos := m.Tokens == d.BestTokens
	portBetter := samePos && m.PortRank > 0 && d.BestPortRank > 0 && (m.PortRank < d.BestPortRank ||
		m.PortRank == d.BestPortRank && m.PortGap > 0 && d.BestPortGap > 0 && m.PortGap <= d.BestPortGap*directionPortGapShare)
	hiddenBetter := samePos && m.HiddenMeasured && d.HiddenSeen && m.Hidden > d.BestHidden
	sameLayer := samePos && m.HiddenMeasured && d.HiddenSeen && m.Hidden == d.BestHidden
	modulesBetter := sameLayer && m.ModulesMeasured && d.ModulesSeen && m.Modules > d.BestModules
	// at the same tokens, a rate more than directionRateShare above the direction's fastest: 12/10
	// 02:52:26 every token agreed, the run was verification 11 of 15 of its direction with no
	// measure left to rise but its rate, and a faster run would have been no progress either
	rateBetter := samePos && m.Rate > 0 && d.BestRate > 0 && m.Rate > d.BestRate*(1+directionRateShare)
	progressed := !first && (m.TookPermille > d.BestTookPermille || m.Units > d.BestUnits || m.Tokens > d.BestTokens || m.Groups > d.BestGroups || rankBetter || portBetter || hiddenBetter || modulesBetter || rateBetter)
	if m.Tokens > d.BestTokens {
		d.BestPortRank, d.BestPortGap, d.BestHidden, d.HiddenSeen = 0, 0, 0, false
		d.BestRate, d.BestRateCounted = 0, false
	}
	if m.Tokens >= d.BestTokens && directionRateTakes(m, d) {
		d.BestRate, d.BestRateCounted = m.Rate, m.RateCounted
	}
	atBest := m.Tokens >= d.BestTokens
	if atBest && m.HiddenMeasured && (!d.HiddenSeen || m.Hidden > d.BestHidden) {
		d.BestHidden, d.HiddenSeen = m.Hidden, true
		d.BestModules, d.ModulesSeen = 0, false
	}
	if atBest && m.HiddenMeasured && m.Hidden == d.BestHidden && m.ModulesMeasured && (!d.ModulesSeen || m.Modules > d.BestModules) {
		d.BestModules, d.ModulesSeen = m.Modules, true
	}
	switch {
	case !atBest || m.PortRank == 0:
	case d.BestPortRank == 0 || m.PortRank < d.BestPortRank:
		d.BestPortRank, d.BestPortGap = m.PortRank, m.PortGap
	case m.PortRank == d.BestPortRank && m.PortGap > 0 && (d.BestPortGap <= 0 || m.PortGap < d.BestPortGap):
		d.BestPortGap = m.PortGap
	}
	switch {
	case m.Tokens > d.BestTokens:
		d.BestRank = m.Rank
	case m.Tokens == d.BestTokens && m.Rank > 0 && (d.BestRank == 0 || m.Rank < d.BestRank):
		d.BestRank = m.Rank
	}
	d.BestTookPermille = max(d.BestTookPermille, m.TookPermille)
	d.BestUnits = max(d.BestUnits, m.Units)
	if m.Tokens > d.BestTokens {
		d.BestTokensAt = at
	}
	d.BestTokens = max(d.BestTokens, m.Tokens)
	d.BestGroups = max(d.BestGroups, m.Groups)
	if progressed {
		d.Budget += directionLength()
		d.ClosedAt = time.Time{}
	}
	if gate != "" && !progressed && d.Verifications >= d.Budget {
		d.ClosedAt = at
	}
	return d, progressed
}

// Closed: the direction used its budget with no meaningful progress.
func (d *DirectionStat) Closed() bool {
	return d != nil && !d.ClosedAt.IsZero() && !gateOutsideUnit(d.LastGate)
}

func (d *DirectionStat) reopenForRank() bool {
	if !d.Closed() || d.LastGate != "integration_wrong_tokens" || d.BestRank > 0 || d.RankReopened {
		return false
	}
	d.ClosedAt, d.Budget, d.RankReopened = time.Time{}, d.Verifications+directionLength(), true
	return true
}

// reopenForModules: a direction closed on integration_wrong_tokens, its hidden states measured,
// with the port giving none of the modules inside the first layer apart and its runs given those
// modules' names in at most one verification — none after which its conversation could answer
// them — is given once the verifications a direction is given at first.
func (d *DirectionStat) reopenForModules() bool {
	if !d.Closed() || d.LastGate != "integration_wrong_tokens" || !d.HiddenSeen || d.ModulesSeen || d.ModulesOffered > 1 || d.ModulesReopened {
		return false
	}
	d.ClosedAt, d.Budget, d.ModulesReopened = time.Time{}, d.Verifications+directionLength(), true
	return true
}

const directionModulesReopenedFmt = "eval_direction: %[1]s: the direction %[2]s, closed at %[3]s on integration_wrong_tokens with its runner giving none of the modules inside the first layer apart, their names given to it in %[4]d verification(s), is given %[5]d verification(s) more"

const directionReopenedFmt = "eval_direction: %[1]s: the direction %[2]s, closed at %[3]s on integration_wrong_tokens before the rank the model's implementation gives the port's token at the first position they differ was measured, is given %[4]d verification(s) more"

const gateDirectionClosedFmt = "integration_direction_closed: the processes of %[1]s are the direction %[2]s, closed at %[3]s after %[4]d verification(s) with no meaningful progress — at most %[5]d%% of the model taken in by its runner, kernels of at most %[6]d unit(s) launched by it, %[7]d token(s) agreeing; a run in it is not evaluated again"

// directionClosedGate: a run in a closed direction, said with what the direction measured.
// portHiddenChanged: what in a run's own "hidden:" line at generated token 0 differs from the
// direction's last evaluated run — a name that run's line did not give, or a value more than
// hiddenApartShare from that run's — or that that run's line was not recorded; "" when nothing
// does, or the run's line gives nothing.
func (d *DirectionStat) portHiddenChanged(port []HiddenValue) string {
	if d == nil || len(port) == 0 {
		return ""
	}
	if len(d.PortHidden) == 0 {
		return directionPortHiddenUnrecorded
	}
	was := map[string]float64{}
	for _, h := range d.PortHidden {
		was[h.Key] = h.V
	}
	for _, h := range port {
		v, ok := was[h.Key]
		if !ok {
			return fmt.Sprintf(directionPortHiddenNewFmt, h.Key)
		}
		if math.Abs(h.V-v) > hiddenApartShare*math.Abs(v) && math.Abs(h.V-v) > 1e-6 {
			return fmt.Sprintf(directionPortHiddenMovedFmt, h.Key, v, h.V)
		}
	}
	return ""
}

// portHiddenFirst: the runner's own "hidden:" line at generated token 0.
func portHiddenFirst(br EvalBenchRun) []HiddenValue {
	if len(br.PortHiddenBy) > 0 {
		return br.PortHiddenBy[0]
	}
	return br.PortHidden
}

const (
	directionPortHiddenUnrecorded = "the last evaluated run of it left no \"hidden:\" line recorded"
	directionPortHiddenNewFmt     = "its runner's \"hidden:\" line gives %[1]s, its last evaluated run's did not"
	directionPortHiddenMovedFmt   = "its runner's \"hidden:\" line gives %[1]s %.4[3]g, its last evaluated run's %.4[2]g"
	directionClosedEvaluatedFmt   = "eval: %[1]s %[2]s: the direction %[3]s, closed at %[4]s, is evaluated: %[5]s"
)

func directionClosedGate(file string, d *DirectionStat) (string, string) {
	return "integration_direction_closed", fmt.Sprintf(gateDirectionClosedFmt, file, d.Key, d.ClosedAt.UTC().Format("01/02 15:04"),
		d.Verifications, d.BestTookPermille/10, d.BestUnits, d.BestTokens)
}

const (
	directionsHeadFmt   = "\nthe directions this unit's end-to-end runs have taken (measured; each: verifications used of its budget, the most of the model's %[1]s its runner took in, units whose kernels that runner launched itself, tokens agreeing with the model's own implementation):"
	directionLineFmt    = "\n  %[1]s — %[2]d/%[3]d, %[4]d%%, %[5]d unit(s), %[6]d token(s)%[7]s"
	directionShutFmt    = ", closed at %[1]s"
	directionHiddenFmt  = ", %[1]d of the implementation's hidden states agreeing from the first"
	directionModulesFmt = ", %[1]d module(s) inside the first layer apart agreeing before the first apart there"
	directionPortFmt    = ", the port's logits ranking the implementation's token %[1]s"
	directionRankFmt    = ", the model's implementation ranking the port's token %[1]d at the first position they differ"
)

// summary: the book's directions as measured, oldest first — facts only, inserted into the gate
// text the conversation and the unit's next attempt are given.
func (b *DirectionBook) summary(modelBytes int64) string {
	if b == nil || len(b.Dirs) == 0 {
		return ""
	}
	var ds []*DirectionStat
	for _, d := range b.Dirs {
		ds = append(ds, d)
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].FirstAt.Before(ds[j].FirstAt) })
	out := fmt.Sprintf(directionsHeadFmt, gib(modelBytes))
	for _, d := range ds {
		shut := ""
		if d.BestRank > 0 {
			shut = fmt.Sprintf(directionRankFmt, d.BestRank)
		}
		if d.BestPortRank > 0 {
			shut += fmt.Sprintf(directionPortFmt, directionPortText(d.BestPortRank, d.BestPortGap))
		}
		if d.HiddenSeen {
			shut += fmt.Sprintf(directionHiddenFmt, d.BestHidden)
		}
		if d.ModulesSeen {
			shut += fmt.Sprintf(directionModulesFmt, d.BestModules)
		}
		if d.Closed() {
			shut += fmt.Sprintf(directionShutFmt, d.ClosedAt.UTC().Format("01/02 15:04"))
		}
		out += fmt.Sprintf(directionLineFmt, d.Key, d.Verifications, d.Budget, d.BestTookPermille/10, d.BestUnits, d.BestTokens, shut)
	}
	return out
}

// directionProgramPaths: the programs a direction's key names ("python3.10 pytools/e2e_infer.py
// [port] + build/e2e_all_check [port]" → pytools/e2e_infer.py, build/e2e_all_check).
func directionProgramPaths(key string) []string {
	var out []string
	for _, piece := range strings.Split(key, " + ") {
		piece = strings.TrimSpace(piece)
		if i := strings.LastIndex(piece, " ["); i >= 0 {
			piece = piece[:i]
		}
		f := strings.Fields(piece)
		if len(f) == 0 {
			continue
		}
		out = append(out, f[len(f)-1])
	}
	return out
}

const (
	directionPortAbsent   = 1 << 30
	directionPortGapShare = 0.95
	// directionRateShare: how much faster than the direction's fastest a run at the same tokens is
	// to count as progress — the share by which the judge tells a module's value apart
	directionRateShare    = hiddenApartShare
	directionPortRankFmt  = "%[1]d, %.4[2]g below its first"
	directionPortNotAmong = "not among them"
	directionPortNotRead  = "not measured"
)

func directionHiddenText(n int, measured bool) string {
	if !measured {
		return directionPortNotRead
	}
	return strconv.Itoa(n)
}

func directionPortText(rank int, gap float64) string {
	switch {
	case rank == 0:
		return directionPortNotRead
	case rank == directionPortAbsent:
		return directionPortNotAmong
	}
	return fmt.Sprintf(directionPortRankFmt, rank, gap)
}

const directionSameBytesFmt = "\n%[1]s is byte for byte %[2]s, so the run is the direction %[3]s"

func (b *DirectionBook) sameBytes(ws, key string) (string, string) {
	own := directionProgramPaths(key)
	if b == nil || len(own) != 1 {
		return key, ""
	}
	read := func(p string) ([]byte, error) {
		if !filepath.IsAbs(p) {
			p = filepath.Join(ws, p)
		}
		return os.ReadFile(p)
	}
	raw, err := read(own[0])
	if err != nil {
		return key, ""
	}
	shape := strings.Replace(key, own[0], "", 1)
	var ds []*DirectionStat
	for _, d := range b.Dirs {
		ds = append(ds, d)
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].FirstAt.Before(ds[j].FirstAt) })
	for _, d := range ds {
		if d.Key == key {
			break
		}
		ps := directionProgramPaths(d.Key)
		if len(ps) != 1 || ps[0] == own[0] || strings.Replace(d.Key, ps[0], "", 1) != shape {
			continue
		}
		if other, err := read(ps[0]); err == nil && bytes.Equal(raw, other) {
			return d.Key, fmt.Sprintf(directionSameBytesFmt, own[0], ps[0], d.Key)
		}
	}
	return key, ""
}

// %[1]s the script, %[2]s the direction, %[3]s when it closed
const e2eClosedDirectionFmt = "%[1]s names every program of the direction closed at %[3]s: %[2]s"

// e2eClosedDirections: the closed directions of the unit every program of which the unit's
// e2e.sh in tree names outside a comment — measured from the script before any build or run.
// 11/23 the integration's e2e.sh still ran build/e2e_all_check, pytools/e2e_infer.py and
// pytools/e2e_weights.py, whose direction had used its budget, and each verification would have
// built for minutes to be told so.
func e2eClosedDirections(tree, unitID string, book *DirectionBook) []string {
	if book == nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(tree, devE2EScript(unitID)))
	if err != nil {
		return nil
	}
	var code []string
	for _, l := range strings.Split(string(raw), "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
			code = append(code, l)
		}
	}
	text := strings.Join(code, "\n")
	var out []string
	for key, d := range book.Dirs {
		if !d.Closed() {
			continue
		}
		progs := directionProgramPaths(key)
		all := len(progs) > 0
		for _, p := range progs {
			if !strings.Contains(text, filepath.Base(p)) {
				all = false
				break
			}
		}
		if all {
			out = append(out, fmt.Sprintf(e2eClosedDirectionFmt, devE2EScript(unitID), key, d.ClosedAt.UTC().Format("01/02 15:04")))
		}
	}
	sort.Strings(out)
	return out
}

const directionSourceFmt = "\n%[1]s was built from %[2]s, the rate program's counterpart, so the run is the direction %[3]s"

func runnerSource(ws, exe string, build ProcTrace, counterparts []string) string {
	if exe == "" || len(counterparts) == 0 {
		return ""
	}
	abs := func(p string) string {
		if !filepath.IsAbs(p) {
			p = filepath.Join(ws, p)
		}
		return filepath.Clean(p)
	}
	counterpart := func(arg string) string {
		for _, c := range counterparts {
			if arg == c || strings.HasSuffix(arg, "/"+c) {
				return c
			}
		}
		return ""
	}
	type step struct {
		out  string
		args []string
	}
	var steps []step
	for _, cl := range buildCmdlines(build) {
		m := outputArgRe.FindAllStringSubmatch(cl, -1)
		if len(m) == 0 {
			continue
		}
		steps = append(steps, step{abs(m[len(m)-1][1]), strings.Fields(cl)})
	}
	var from func(target string, depth int) string
	from = func(target string, depth int) string {
		if depth > 2 {
			return ""
		}
		for _, s := range steps {
			if s.out != target {
				continue
			}
			for _, a := range s.args {
				if c := counterpart(a); c != "" {
					return c
				}
				if strings.HasSuffix(a, ".o") {
					if c := from(abs(a), depth+1); c != "" {
						return c
					}
				}
			}
		}
		return ""
	}
	if c := from(filepath.Clean(exe), 0); c != "" {
		return c
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		return ""
	}
	for _, s := range steps {
		if strings.HasSuffix(s.out, ".o") || s.out == filepath.Clean(exe) {
			continue
		}
		if c := from(s.out, 0); c != "" {
			if other, err := os.ReadFile(s.out); err == nil && bytes.Equal(raw, other) {
				return c
			}
		}
	}
	return ""
}

// directionSame: the measures two runs of one direction give alike — what the runner took in of
// the model, the units whose kernels it launched, the tensor groups it launched one for, the
// tokens that agree, and, where the judge measured them, where the implementation ranks the
// port's first differing token and how many hidden states agree from the first.
func directionSame(a, b DirectionMeasure) bool {
	return a.TookPermille == b.TookPermille && a.Units == b.Units && a.UnitsOf == b.UnitsOf &&
		a.Groups == b.Groups && a.GroupsOf == b.GroupsOf && a.Tokens == b.Tokens &&
		a.Rank == b.Rank && a.HiddenMeasured == b.HiddenMeasured && a.Hidden == b.Hidden &&
		a.ModulesMeasured == b.ModulesMeasured && a.Modules == b.Modules
}

// %[1]d of the model per mille, %[2]d/%[3]d units, %[4]d/%[5]d groups, %[6]d tokens, %[7]d rank, %[8]d hidden
const directionMeasureFmt = "%[1]d‰ of the model, %[2]d of %[3]d units, %[4]d of %[5]d groups, %[6]d token(s) agreeing, the implementation ranking the port's first differing token %[7]d, %[8]d hidden state(s) agreeing"

func directionMeasureText(m DirectionMeasure) string {
	return fmt.Sprintf(directionMeasureFmt, m.TookPermille, m.Units, m.UnitsOf, m.Groups, m.GroupsOf, m.Tokens, m.Rank, m.Hidden)
}

// directionMeasuredEnough: a run measured enough of the model for sameMeasured to tell one
// direction from another by it — a run that read none of the model and generated nothing measures
// the same as every other such run.
func directionMeasuredEnough(m DirectionMeasure) bool {
	return m.TookPermille > 0 && m.UnitsOf > 0 && m.GroupsOf > 0
}

// sameMeasured: the direction, other than key, whose runs measured just what m does and which has
// no budget left — the one key would be a new name for; nil when there is none.
func (b *DirectionBook) sameMeasured(key, gate string, m DirectionMeasure) *DirectionStat {
	if gateOutsideUnit(gate) || !directionMeasuredEnough(m) {
		return nil
	}
	var keys []string
	for k := range b.Dirs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		d := b.Dirs[k]
		if k == key || d.Verifications < d.Budget || !d.LastMeasured || !directionSame(d.Last, m) {
			continue
		}
		return d
	}
	return nil
}

// A closed direction's text gave the tokens its best run agreed on and nothing of when, nor that
// no branch held that run's tree: 12/22 15:02:21 src/driver/generate_cli.cpp [port] was closed
// at 29 tokens, reached at 05:51 by a tree no branch held, the most the unit's -most branch held
// being 27 (3118185f), and runs agreeing on 27 were no progress against it.

const (
	// %[1]d the direction's best tokens, %[2]s when they were reached
	directionBestAtFmt = "\n[THE DIRECTION'S MOST TOKENS AGREEING — measured]\nits runs agreed on at most %[1]d token(s), first at %[2]s"
	// %[1]d the tokens the kept tree's run agreed on, %[2]s its branch, %[3]s the commit, %[4]s when verified
	directionBestKeptFmt   = "; the tree of the unit's run that agreed on the most tokens, short of all, kept on a branch agreed on %[1]d: branch %[2]s, commit %[3]s, verified at %[4]s\n"
	directionBestUnkeptFmt = "; no branch holds a tree of the unit's run that agreed on the most tokens, short of all\n"
)

// directionBestText: when the direction's best tokens were reached, and what the unit's most
// tree on a branch agreed on (e2e_most_tree.go).
func directionBestText(unitID string, d *DirectionStat) string {
	if d == nil || d.BestTokens <= 0 {
		return ""
	}
	at := "an unrecorded time"
	if !d.BestTokensAt.IsZero() {
		at = d.BestTokensAt.UTC().Format("01/02 15:04:05")
	}
	t := fmt.Sprintf(directionBestAtFmt, d.BestTokens, at)
	if k, ok := e2eMostKept(unitID); ok {
		return t + fmt.Sprintf(directionBestKeptFmt, k.Agreed, k.Branch, k.Commit, k.At.UTC().Format("01/02 15:04:05"))
	}
	return t + directionBestUnkeptFmt
}

// A direction's progress was measured against the most tokens any of its runs agreed on, also when
// no branch held that run's tree for a conversation to go on from: 12/22 05:51 a tree agreed on 29,
// 06:11 its conversation replaced the MoE swiglu and the tree was gone, the unit's -most branch
// later held one agreeing on 27, and verifications 22 to 24 agreed on 27 — the port's logits
// ranking the implementation's token 2, 0.125 below its first, where at 29 it ranked it 3, 0.375
// below — each no progress against 29, and the direction closed at 14:02.

// directionKeptFmt: %[1]s the unit, %[2]s the direction, %[3]d its most tokens, %[4]s when,
// %[5]d the kept tree's, %[6]s its branch, %[7]d verifications given, "" or the reopening
const directionKeptFmt = "eval_direction: %[1]s: the direction %[2]s agreed on at most %[3]d token(s), at %[4]s, a tree no branch holds; the unit's tree kept on %[6]s agreed on %[5]d, and the direction's progress is measured from %[5]d%[7]s"

const directionKeptReopenedFmt = ", the direction, closed at %[1]s, given %[2]d verification(s) more"

// measureFromKept: a direction whose most tokens are more than the unit's tree kept on a branch
// agreed on (e2e_most_tree.go), with no tree whose tokens all agreed kept (e2e_agreed_tree.go),
// measures its progress from the kept tree's tokens — the bests at the position of its most
// tokens set again by the next run, as when a run agrees on more — and, closed, is given the
// verifications a direction is given at first.
func (d *DirectionStat) measureFromKept(unitID, key string) bool {
	if d == nil {
		return false
	}
	if _, agreed := e2eAgreedTreeOf(unitID); agreed {
		return false
	}
	k, ok := e2eMostKept(unitID)
	if !ok || k.Agreed <= 0 || k.Agreed >= d.BestTokens {
		return false
	}
	reopened := ""
	if d.Closed() {
		reopened = fmt.Sprintf(directionKeptReopenedFmt, d.ClosedAt.UTC().Format("01/02 15:04"), directionLength())
		d.ClosedAt, d.Budget = time.Time{}, d.Verifications+directionLength()
	}
	log.Printf(directionKeptFmt, unitID, key, d.BestTokens, d.BestTokensAt.UTC().Format("01/02 15:04:05"), k.Agreed, k.Branch, reopened)
	d.BestTokens, d.BestTokensAt = k.Agreed, k.At
	d.BestRank, d.BestPortRank, d.BestPortGap = 0, 0, 0
	d.BestHidden, d.HiddenSeen, d.BestModules, d.ModulesSeen = 0, false, 0, false
	d.BestRate, d.BestRateCounted = 0, false
	return true
}
