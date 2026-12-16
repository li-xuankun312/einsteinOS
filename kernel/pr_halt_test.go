package kernel

import (
	"strings"
	"testing"
)

// 12/15 22:49:09 gong-sisi2131/einsteinOS's run stopped on conversations that did not start, and
// the pipeline went on to eProsima/Fast-DDS's steps: a halted pipeline runs no later step.
func TestAHaltedPipelineRunsNoLaterStep(t *testing.T) {
	pid := int64(987654)
	defer func() {
		prHaltMu.Lock()
		delete(prHalted, pid)
		prHaltMu.Unlock()
	}()
	if prHaltedErr(pid) != nil {
		t.Fatal("not halted yet")
	}
	prHalt(pid, "the conversations of unit u75d06a2fd9 did not start — what the last said: [API Error] API 400: Invalid authorization")
	_, err := PRRunNext(pid)
	if err == nil || !strings.Contains(err.Error(), "no more steps") || !strings.Contains(err.Error(), "Invalid authorization") {
		t.Fatalf("%v", err)
	}
}
