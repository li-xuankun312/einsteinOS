package kernel

import (
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 12/12 from 16:04:59 the done-line verifications of five units ran one after another for 34
// minutes with the run's lock held; u4decb4e657, whose conversation had ended at 16:04:58, took
// the lock at 16:38:28 to push, and p3798e66f3c, passed at 16:28:18, was reviewed from 17:42:02.
func TestAVerificationAtADoneLineLetsGoOfTheRunsLockWhileItBuildsAndTests(t *testing.T) {
	r := &devRun{}
	r.mu.Lock()
	building := make(chan struct{})
	release := make(chan struct{})
	done := make(chan UnitVerifyOutcome)
	go func() {
		done <- r.verifyLetGo(func() UnitVerifyOutcome {
			close(building)
			<-release
			return UnitVerifyOutcome{Verified: true}
		})
	}()
	<-building
	took := make(chan struct{})
	go func() { r.mu.Lock(); close(took); r.mu.Unlock() }() // another unit, pushing its verdict
	select {
	case <-took:
	case <-time.After(time.Second):
		t.Fatal("another unit could not take the lock while the verification ran")
	}
	close(release)
	if o := <-done; !o.Verified {
		t.Fatal("the verification's outcome is lost")
	}
	if r.mu.TryLock() {
		t.Fatal("the unit does not hold the lock again after its verification")
	}
	r.mu.Unlock()
}

func TestNoMoreVerificationsRunAtOnceThanTheSlots(t *testing.T) {
	verifySlotsOnce = sync.Once{}
	t.Setenv("EINSTEINOS_VERIFY_AT_ONCE", "2")
	defer func() { verifySlotsOnce = sync.Once{} }()
	var running, most int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			withVerifySlot(func() {
				n := atomic.AddInt32(&running, 1)
				for {
					m := atomic.LoadInt32(&most)
					if n <= m || atomic.CompareAndSwapInt32(&most, m, n) {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
				atomic.AddInt32(&running, -1)
			})
		}()
	}
	wg.Wait()
	if most != 2 {
		t.Errorf("at most %d at once, want 2", most)
	}
	verifySlotsOnce = sync.Once{}
	t.Setenv("EINSTEINOS_VERIFY_AT_ONCE", "")
	if verifyAtOnce() != 1 {
		t.Errorf("unset: %d at once", verifyAtOnce())
	}
}

// a part's write can start a verification after the attempt's conversation ended: the attempt
// reads what it found only once it has ended.
func TestTheAttemptWaitsForItsVerificationsRunningWithTheLockLetGo(t *testing.T) {
	old := verificationsPoll
	verificationsPoll = 5 * time.Millisecond
	defer func() { verificationsPoll = old }()
	r := &devRun{}
	r.mu.Lock()
	n := 1
	go func() {
		time.Sleep(40 * time.Millisecond)
		r.mu.Lock()
		n = 0
		r.mu.Unlock()
	}()
	start := time.Now()
	waitVerifications(r, &n)
	if n != 0 || time.Since(start) < 30*time.Millisecond {
		t.Fatalf("returned with %d running after %s", n, time.Since(start))
	}
	r.mu.Unlock()
}

// with verifications beside each other their GPU tests still run one after another, as a
// verification's own copies always did (ac70e28e).
func TestTwoVerificationsGPUTestsDoNotRunAtOnce(t *testing.T) {
	var running, most int32
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			onGPUs(func() {
				n := atomic.AddInt32(&running, 1)
				if n > atomic.LoadInt32(&most) {
					atomic.StoreInt32(&most, n)
				}
				time.Sleep(10 * time.Millisecond)
				atomic.AddInt32(&running, -1)
			})
		}()
	}
	wg.Wait()
	if most != 1 {
		t.Fatalf("%d GPU stages at once", most)
	}
}

func TestATestShRunHoldsTheGPUsStage(t *testing.T) {
	bootKernel()
	ws := t.TempDir()
	write(t, ws, ".einsteinOS/verify/u_gpu1/build.sh", "exit 0\n")
	write(t, ws, ".einsteinOS/verify/u_gpu1/test.sh", "sleep 0.3\n")
	defer os.RemoveAll(unitTmpDir("u_gpu1"))
	done := make(chan struct{})
	go func() {
		runUnitVerifyWith(ws, "u_gpu1", "", UnitRequirements{}, []string{".einsteinOS/verify/u_gpu1/build.sh"}, 30e9, 30e9)
		close(done)
	}()
	held := false
	for i := 0; i < 100 && !held; i++ {
		time.Sleep(10 * time.Millisecond)
		if gpuStageMu.TryLock() {
			gpuStageMu.Unlock()
		} else {
			held = true
		}
	}
	<-done
	if !held {
		t.Fatal("test.sh ran without the GPUs' stage held")
	}
}
