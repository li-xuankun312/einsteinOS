package kernel

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// When the server says the account has too many conversations at once (rate_limit_error
// concurrent_limit_reached), no further conversation is started until one of those running
// ends: the room is what the server took, the running less the refused. 11/19 08:10–08:17
// three conversations (49edf410, ef4f180a, a2983f70) were refused so at their first request,
// sixteen units' dev and review conversations side by side, and the run went on starting more.
func TestNoConversationIsStartedBeyondWhatTheServerTook(t *testing.T) {
	bootKernel()
	old := convExecFn
	t.Cleanup(func() { convExecFn = old; ResetConversationRoom() })
	ResetConversationRoom()

	release := make(chan struct{})
	started := make(chan string, 8)
	SetConvExec(func(pid int64, prompt string) (string, string) {
		ForkSlotTaken() // the child has taken what its fork handed it, as the model's does
		started <- prompt
		if prompt == "refused" {
			ConcurrentLimitReached() // the server refuses this one: three were running with it
			return `[Error] {"type":"error","error":{"type":"rate_limit_error","details":{"error_code":"concurrent_limit_reached"}}}`, ""
		}
		<-release
		return "", ""
	})
	for _, p := range []string{"unit25-review", "unit28-dev", "unit36-dev"} {
		if _, err := ForkWithRole(p, ".", "role_"+p); err != nil {
			t.Fatal(err)
		}
		<-started
	}
	r, _ := ForkWithRole("refused", ".", "role_refused")
	<-started
	Wait(r)
	if room := ConversationRoom(); room != 3 {
		t.Fatalf("room after the refusal %d, want 3 (the running ones)", room)
	}

	next := make(chan int64, 1)
	go func() {
		pid, _ := ForkWithRole("unit41-dev", ".", "role_unit41-dev")
		next <- pid
	}()
	select {
	case p := <-started:
		t.Fatalf("%s was started beside the three the server took", p)
	case <-time.After(300 * time.Millisecond):
	}
	release <- struct{}{} // one of the three ends
	if p := <-started; p != "unit41-dev" {
		t.Fatalf("started %s", p)
	}
	close(release)
	Wait(<-next)
}

// The run starts no more units than the server takes conversations at once: a unit started
// past it would hold a mirror and a clone while its fork waits.
func TestNoMoreUnitsRunThanTheServerTakesConversations(t *testing.T) {
	old := devRepoLocalDirHook
	devRepoLocalDirHook = func(string) (string, error) { return "", errors.New("no clone in this test") }
	defer func() { devRepoLocalDirHook = old }()
	ResetConversationRoom()
	defer ResetConversationRoom()
	convRoomMu.Lock()
	convLive = 2
	convRoomMu.Unlock()
	ConcurrentLimitReached() // two running, one refused: the server takes one
	convRoomMu.Lock()
	convLive = 0
	convRoomMu.Unlock()

	mods := []DevModule{{Name: "A.lean", Hash: "a", Bytes: 100}, {Name: "B.lean", Hash: "b", Bytes: 100}}
	p := newDevPlan("o/r", "s", mods, [][]string{{"A.lean"}, {"B.lean"}}, "plan")
	leaves := p.Leaves()
	r := &devRun{repo: "o/r", devRepo: "o/d", branch: "b", plan: p, raw: map[string]UnitRequirements{
		leaves[0].ID: {Sources: []string{"src/a.cpp"}}, leaves[1].ID: {Sources: []string{"src/b.cpp"}}}}
	var mu sync.Mutex
	active, most, started := 0, 0, 0
	attempt := func(u DevPlanNode, idx, total int) (string, bool, bool) {
		mu.Lock()
		active++
		started++
		if active > most {
			most = active
		}
		mu.Unlock()
		time.Sleep(100 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		r.mu.Lock()
		p.MarkUnitPass(u)
		r.mu.Unlock()
		return "", true, false
	}
	r.schedule("", map[string]bool{}, attempt)
	if most != 1 || started != 2 {
		t.Fatalf("%d units ran at once with room for 1; %d started", most, started)
	}
}

// 11/30 08:53:15, 08:58:59 and 09:03:36 refusals with 7, 6 and 6 running each took a place off
// a room of 6, 5 and 4 and doubled the wait: a refusal with more running than the room measured
// leaves the room as it is
func TestARefusalPastTheRoomLeavesTheRoom(t *testing.T) {
	ResetConversationRoom()
	defer ResetConversationRoom()
	oldFile := convRoomFile
	convRoomFile = func() string { return filepath.Join(t.TempDir(), "room.json") }
	defer func() { convRoomFile = oldFile }()
	convRoomMu.Lock()
	oldLive := convLive
	convRoom, convLive = 4, 6
	convRoomWidened = time.Now()
	quiet := convRoomQuietNow()
	convRoomMu.Unlock()
	defer func() { convRoomMu.Lock(); convLive = oldLive; convRoomMu.Unlock() }()
	ConcurrentLimitReached()
	convRoomMu.Lock()
	room, q := convRoom, convRoomQuietNow()
	convLive = 4
	convRoomMu.Unlock()
	if room != 4 || q != quiet {
		t.Fatalf("room %d wait %v, want 4 and %v", room, q, quiet)
	}
	ConcurrentLimitReached() // within the room: a smaller one
	convRoomMu.Lock()
	room = convRoom
	convRoomMu.Unlock()
	if room != 3 {
		t.Fatalf("a refusal within the room left it %d", room)
	}
}

// 12/01 05:49:29 a restart read a room of 5 refused 1h2m before and gave six places back at once —
// 11 at once — and 06:09:57 the server refused a conversation with 6 running: the time before a
// restart gives no place back
func TestARestartGivesNoPlaceBackForTheTimeBeforeIt(t *testing.T) {
	old := convRoomFile
	p := filepath.Join(t.TempDir(), "conv_room.json")
	convRoomFile = func() string { return p }
	t.Cleanup(func() { convRoomFile = old; ResetConversationRoom() })
	b, _ := json.Marshal(convRoomSaved{Room: 5, Refused: time.Now().Add(-62 * time.Minute)})
	os.WriteFile(p, b, 0o600)
	convRoomMu.Lock()
	convRoom, convRoomSince, convRoomLoaded = 0, time.Time{}, false
	loadConvRoomLocked()
	widenLocked()
	got := convRoom
	convRoomMu.Unlock()
	if got != 5 {
		t.Fatalf("room %d after the restart", got)
	}
}

// 12/01 06:45:32 the wait before a place is given back was 40m; the restart at 07:44:28 began from
// 10m, and the place given back at 07:55:01 was refused at 08:08:59: a restart keeps the wait
func TestARestartKeepsTheWaitTheRefusalsMade(t *testing.T) {
	old := convRoomFile
	p := filepath.Join(t.TempDir(), "conv_room.json")
	convRoomFile = func() string { return p }
	t.Cleanup(func() { convRoomFile = old; ResetConversationRoom() })
	convRoomMu.Lock()
	convRoom, convRoomRefused, convRoomQuietCur = 5, time.Now().Add(-59*time.Minute), 40*time.Minute
	saveConvRoomLocked()
	convRoom, convRoomSince, convRoomQuietCur, convRoomLoaded = 0, time.Time{}, 0, false
	loadConvRoomLocked()
	wait := convRoomQuietNow()
	convRoomSince = time.Now().Add(-11 * time.Minute)
	widenLocked()
	got := convRoom
	convRoomMu.Unlock()
	if wait != 40*time.Minute || got != 5 {
		t.Fatalf("wait %v, room %d 11m after the restart", wait, got)
	}
}

// 12/01 16:50:07 the room went from 5 to 46 at once, the conversations of an attempt ended and none
// asking for a place in the hours since the last refusal: one place is given back at a time, the
// next a whole wait after it
func TestALongQuietGivesOnePlaceBackAtATime(t *testing.T) {
	t.Cleanup(ResetConversationRoom)
	convRoomMu.Lock()
	convRoom, convRoomLoaded, convRoomQuietCur = 5, true, 0
	convRoomSince, convRoomRefused = time.Now().Add(-6*time.Hour), time.Now().Add(-6*time.Hour)
	widenLocked()
	first := convRoom
	widenLocked()
	second := convRoom
	convRoomMu.Unlock()
	if first != 6 || second != 6 {
		t.Fatalf("room %d, then %d", first, second)
	}
}
