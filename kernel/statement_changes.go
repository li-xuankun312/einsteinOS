package kernel

// statement_changes.go — a theorem statement a theory conversation changed after verification
// is recorded with what changed in its shape, and the record goes into the chunk's theory.
//
// 11/04 03:11:55 (chunk 5) `sgn_neg (s : Int) : sgn (-s) = - sgn s` became
// `sgn_samples : sgn 5 = 1 ∧ sgn (-5) = -1 ∧ sgn 0 = 0` — a property for every s replaced by
// three instances — and at 03:13:08 `pooled_rows_fit` gained a hypothesis. Both were applied
// (the sandbox had them; df6de787 stopped blocking corrections) and logged, and nothing else:
// dev and review read the weaker statements as the specification. The change is not blocked
// here either — a correction is what verification is for — but it is measured and written
// next to the module, so whoever implements or reviews it knows which statements are not the
// original reading of the reference.

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"sync"
)

// StatementChange is one measured change of a theorem statement.
type StatementChange struct {
	File, Old, New string
	Signals        []string // what changed in the statement's shape
}

var (
	stmtMu      sync.Mutex
	stmtChanges = map[string][]StatementChange{} // conv id -> changes, in order
	binderRe    = regexp.MustCompile(`[({\[][^(){}\[\]]*:[^(){}\[\]]*[)}\]]`)
)

// statementSignals measures how a statement changed: binders (the "for every x" part) lost,
// hypotheses added, or only the claim itself.
func statementSignals(old, new string) []string {
	ob, nb := len(binderRe.FindAllString(old, -1)), len(binderRe.FindAllString(new, -1))
	oq, nq := strings.Count(old, "∀"), strings.Count(new, "∀")
	var sig []string
	if ob+oq > 0 && nb+nq == 0 {
		sig = append(sig, "every variable of the statement is gone: a property stated for all values became a statement about fixed values")
	} else if nb+nq < ob+oq {
		sig = append(sig, fmt.Sprintf("fewer quantified variables (%d → %d)", ob+oq, nb+nq))
	}
	if nb > ob && ob+oq > 0 && nb+nq > 0 {
		sig = append(sig, fmt.Sprintf("more hypotheses/binders (%d → %d): the statement holds in fewer cases", ob, nb))
	}
	if len(sig) == 0 {
		sig = append(sig, "the claim changed")
	}
	return sig
}

// RecordStatementChange records a changed statement for conversation convID.
func RecordStatementChange(convID, file, old, new string) []string {
	sig := statementSignals(old, new)
	stmtMu.Lock()
	stmtChanges[convID] = append(stmtChanges[convID], StatementChange{File: file, Old: old, New: new, Signals: sig})
	stmtMu.Unlock()
	return sig
}

// unitMirrorRe: the unit whose mirror a path is in (devUnitMirrorDir: <repo>-<unit id>/…)
var unitMirrorRe = regexp.MustCompile(`-((?:u|p)[0-9a-f]{10}|uintegration[0-9a-f]{12})/`)

var stmtByUnit = map[string][]StatementChange{} // unit id -> changes in its mirror, in order

// RecordStatementChangeAt records a changed statement of the file at fullPath for conversation
// convID, as RecordStatementChange does, and for the unit whose mirror holds the file, whichever
// of the unit's conversations made it — what the unit's review is given (UnitStatementChanges).
func RecordStatementChangeAt(convID, fullPath, old, new string) []string {
	sig := RecordStatementChange(convID, path.Base(fullPath), old, new)
	if m := unitMirrorRe.FindStringSubmatch(fullPath); m != nil {
		stmtMu.Lock()
		stmtByUnit[m[1]] = append(stmtByUnit[m[1]], StatementChange{File: path.Base(fullPath), Old: old, New: new, Signals: sig})
		stmtMu.Unlock()
	}
	return sig
}

// UnitStatementChanges returns the changes recorded in unitID's mirror.
func UnitStatementChanges(unitID string) []StatementChange {
	stmtMu.Lock()
	defer stmtMu.Unlock()
	return append([]StatementChange(nil), stmtByUnit[unitID]...)
}

// %[1]s the changes, each as renderStatementChangeLines writes it
const reviewStatementChangesFmt = "[THEOREM STATEMENTS THE UNIT'S CONVERSATIONS CHANGED — measured by the kernel]\n%[1]s"

// renderStatementChangeLines: each change, its file, its statement before and after and what
// the kernel measured of it.
func renderStatementChangeLines(ch []StatementChange) string {
	var b strings.Builder
	for _, c := range ch {
		b.WriteString(fmt.Sprintf("- %s\n  was: %s\n  now: %s\n  measured: %s\n", c.File, c.Old, c.New, strings.Join(c.Signals, "; ")))
	}
	return b.String()
}

// reviewStatementChanges: the block a unit's review is given of the statements its
// conversations changed, or "". 12/24 23:19:15 u3c54588b18's conversation replaced
// gate_neg_nonpos (sq eps s, s < 0 → gateInput sq eps s ≤ 0) with sign_neg (sign s = -1), and
// at 23:18:04 and 23:18:09 changed a16_props and back; the kernel measured them ("fewer
// quantified variables (3 → 2)", "the claim changed") and only logged them, and the unit's
// review, given none of it, passed it at 00:41:46.
func reviewStatementChanges(unitID string) string {
	ch := UnitStatementChanges(unitID)
	if len(ch) == 0 {
		return ""
	}
	return fmt.Sprintf(reviewStatementChangesFmt, renderStatementChangeLines(ch))
}

// StatementChangesFor returns the changes recorded for convID.
func StatementChangesFor(convID string) []StatementChange {
	stmtMu.Lock()
	defer stmtMu.Unlock()
	return append([]StatementChange(nil), stmtChanges[convID]...)
}

// renderStatementChanges is the block appended to a chunk's theory.
func renderStatementChanges(ch []StatementChange) string {
	if len(ch) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n/-! [measured by the kernel] STATEMENTS CHANGED AFTER VERIFICATION in this chunk.\n")
	b.WriteString("These are not the first reading of the reference: check each against the reference code before implementing or accepting it.\n")
	for _, c := range ch {
		b.WriteString(fmt.Sprintf("\n- %s\n  was: %s\n  now: %s\n  measured: %s\n", c.File, c.Old, c.New, strings.Join(c.Signals, "; ")))
	}
	b.WriteString("-/\n")
	return b.String()
}
