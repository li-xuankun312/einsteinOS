package claudeweb

import (
	"errors"
	"testing"
	"time"
)

type fakeRecoverClient struct {
	now     *time.Time
	appear  time.Time // the round's message is persisted from this time on
	tools   []RecoveredTool
	failErr bool
}

func (f *fakeRecoverClient) CompletionStatus(string) (bool, bool, error) {
	return false, f.failErr, nil
}
func (f *fakeRecoverClient) DownloadLastTools(string) ([]RecoveredTool, error) {
	if f.now.Before(f.appear) {
		return []RecoveredTool{{ID: "earlier_round", Name: "bash_tool", Input: `{"command":"ls"}`}}, nil
	}
	return f.tools, nil
}

func fakeClock() (*time.Time, recoverCfg) {
	now := time.Date(2026, 11, 12, 2, 58, 0, 0, time.UTC)
	cfg := defaultRecoverCfg()
	cfg.Now = func() time.Time { return now }
	cfg.Sleep = func(d time.Duration) { now = now.Add(d) }
	cfg.Logf = func(string, ...any) {}
	return &now, cfg
}

// A round of Opus 5.5 runs past any fixed window: the wait lasts until the round's message is
// persisted, and every poll tells the kernel the conversation is alive. 11/12 02:58 unit 5's
// round broke its stream; the 30-minute window would have given up while it was generating.
func TestRecoveryWaitsForTheRoundPastThirtyMinutesAndTouchesEachPoll(t *testing.T) {
	now, cfg := fakeClock()
	want := []RecoveredTool{{ID: "toolu_a", Name: "bash_tool", Input: `{"command":"make"}`}}
	c := &fakeRecoverClient{now: now, appear: now.Add(45 * time.Minute), tools: want}
	touches := 0
	cfg.Touch = func() { touches++ }
	got, err := waitForRoundTools(c, "conv", want, cfg)
	if err != nil || len(got) != 1 || got[0].ID != "toolu_a" {
		t.Fatalf("got %v, %v: the round's message, 45 minutes later", got, err)
	}
	if want := int(45*time.Minute/cfg.Interval) + 1; touches < want {
		t.Fatalf("touched %d times, want every poll (%d)", touches, want)
	}
}

// The server reporting an error ends the wait: the round will never appear.
func TestRecoveryStopsWhenTheServerReportsAnError(t *testing.T) {
	now, cfg := fakeClock()
	c := &fakeRecoverClient{now: now, appear: now.Add(1000 * time.Hour), failErr: true}
	if _, err := waitForRoundTools(c, "conv", []RecoveredTool{{ID: "x", Name: "n", Input: "{}"}}, cfg); err != errRecoverServer {
		t.Fatalf("%v", err)
	}
}

// A window, when one is set, still bounds the wait.
func TestARecoveryWindowWhenSetStillBoundsTheWait(t *testing.T) {
	now, cfg := fakeClock()
	cfg.Window = 5 * time.Minute
	c := &fakeRecoverClient{now: now, appear: now.Add(time.Hour)}
	if _, err := waitForRoundTools(c, "conv", []RecoveredTool{{ID: "x", Name: "n", Input: "{}"}}, cfg); err == nil {
		t.Fatal("a window that elapsed must end the wait")
	}
}

// 12/01 02:37–02:39 three parts sent a Continue after a stream that ended with no stop_reason and
// no tool call, into a round the server was still generating, were refused
// (wiggle_container_in_use) and ended. The Continue waits until the round has settled.
func TestNoContinueIsSentUntilTheRoundSettles(t *testing.T) {
	now, cfg := fakeClock()
	start := *now
	polls := 0
	settled := func(string) (bool, error) { polls++; return polls >= 4, nil }
	if err := waitSettled(&fakeRecoverClient{now: now}, "74a93288-x", settled, cfg); err != nil || polls != 4 || now.Sub(start) != 30*time.Second {
		t.Fatalf("%v polls=%d waited=%v", err, polls, now.Sub(start))
	}
	// a tail that cannot be read is no permission to send; a server error for the conversation ends the wait
	unreadable := func(string) (bool, error) { return true, errors.New("download failed") }
	if err := waitSettled(&fakeRecoverClient{now: now, failErr: true}, "a314bc48-x", unreadable, cfg); !errors.Is(err, errRecoverServer) {
		t.Fatal(err)
	}
	// a tail that never settles ends the wait at the window, not never
	cfg.Window = settleWindow
	start = *now
	never := func(string) (bool, error) { return false, nil }
	if err := waitSettled(&fakeRecoverClient{now: now}, "486e2752-x", never, cfg); !errors.Is(err, errRecoverWindow) || now.Sub(start) != settleWindow {
		t.Fatalf("%v after %v", err, now.Sub(start))
	}
}

// 12/23 07:39 theorize_chunk_5 (0be910ec): the server held no message, and it was polled 15 minutes
func TestAConversationTheServerHoldsNothingOfIsNotWaitedOn(t *testing.T) {
	now, cfg := fakeClock()
	cfg.Window = settleWindow
	polls := 0
	err := waitSettled(&fakeRecoverClient{now: now}, "0be910ec-x", func(string) (bool, error) {
		polls++
		return false, errConvNeverStored
	}, cfg)
	if !errors.Is(err, errConvNeverStored) || polls != 1 {
		t.Fatalf("err %v after %d poll(s)", err, polls)
	}
}
