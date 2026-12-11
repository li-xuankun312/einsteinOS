package kernel

import (
	"encoding/json"
	"testing"
	"time"
)

// 12/11 13:20:22 pd8e380f419's tree passed every gate and was held in memory until its attempt
// ended: a restart then would have verified it again. The pushed tree is in the plan, read back
// as written, until its review's verdict.
func TestATreePushedAfterPassingIsKeptInThePlanUntilItsReview(t *testing.T) {
	p := &DevPlan{}
	at := time.Date(2026, 12, 11, 13, 17, 22, 0, time.UTC)
	p.NotePassedPushed("pd8e380f419", DevPassedPush{Pushed: "einsteinOS/dev-3b59928b8f", At: at, Status: map[string]string{"compile": "pass"}, Changed: []string{"include/baloon/memory.hpp"}})
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var q DevPlan
	if err := json.Unmarshal(b, &q); err != nil {
		t.Fatal(err)
	}
	d, ok := q.PassedPushedOf("pd8e380f419")
	if !ok || d.Pushed != "einsteinOS/dev-3b59928b8f" || !d.At.Equal(at) || d.Status["compile"] != "pass" || len(d.Changed) != 1 {
		t.Fatalf("read back: %+v %v", d, ok)
	}
	q.MarkUnitPass(DevPlanNode{ID: "pd8e380f419", Sources: []string{"x"}})
	if _, ok := q.PassedPushedOf("pd8e380f419"); ok {
		t.Fatal("its review passed: the record is done")
	}
	q.NotePassedPushed("u1", DevPassedPush{Pushed: "b"})
	q.Fail("u1", DevFailure{Kind: "review_fail"})
	if _, ok := q.PassedPushedOf("u1"); ok {
		t.Fatal("its review failed: the record is done")
	}
}
