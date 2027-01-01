package events

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHaltForLogoutStopsListenersUntilLogin(t *testing.T) {
	var mu sync.Mutex
	starts := 0
	start := func(name string, args ...string) (process, error) {
		mu.Lock()
		starts++
		mu.Unlock()
		return newFakeProcess(), nil
	}
	run := func(_ context.Context, _ string, args ...string) (string, error) {
		switch {
		case len(args) > 0 && args[0] == "mail":
			return `{"result":[{"emailUid":"mail-uid"}]}`, nil
		case len(args) > 0 && args[0] == "contact":
			return `{"result":[{"openDingTalkId":"open-self"}]}`, nil
		}
		return "{}", nil
	}
	svc := NewService(Options{Bin: "/fake/dws", Start: start, Run: run})
	svc.mu.Lock()
	svc.ctx = context.Background()
	svc.mu.Unlock()
	defer svc.stopAll()

	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return starts
	}

	svc.Reconnect()
	waitFor(t, "all 5 listeners started", func() bool { return count() == 5 })

	svc.HaltForLogout()

	if n := count(); n != 5 {
		t.Fatalf("starts right after halt = %d, want 5", n)
	}
	for _, src := range Sources {
		st := svc.Source(src)
		if st.State != StateWaitingLogin {
			t.Errorf("%s state = %q, want %q", src, st.State, StateWaitingLogin)
		}
		if st.Detail != detailLoggedOut {
			t.Errorf("%s detail = %q, want %q", src, st.Detail, detailLoggedOut)
		}
	}

	// While halted, Reconnect (e.g. after a dws reinstall) must not restart anything.
	svc.Reconnect()
	time.Sleep(120 * time.Millisecond)
	if n := count(); n != 5 {
		t.Fatalf("Reconnect while halted started %d listeners, want 0 new", n-5)
	}

	// ResumeAfterLogin restarts every unpaused source: 5 more listeners.
	svc.ResumeAfterLogin()
	waitFor(t, "listeners restarted after login", func() bool { return count() == 10 })
	svc.mu.Lock()
	halted := svc.halted
	svc.mu.Unlock()
	if halted {
		t.Errorf("halted still true after ResumeAfterLogin")
	}
}

func TestHaltForLogoutLeavesPausedSourceAlone(t *testing.T) {
	var mu sync.Mutex
	started := map[string]int{}
	argsOf := func(args []string) string {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "+listen-im"):
			return SourceIM
		case strings.Contains(joined, "user_oa_approval"):
			return SourceOA
		case strings.Contains(joined, "user_mail_message"):
			return SourceMail
		}
		return "?"
	}
	start := func(name string, args ...string) (process, error) {
		mu.Lock()
		started[argsOf(args)]++
		mu.Unlock()
		return newFakeProcess(), nil
	}
	run := func(_ context.Context, _ string, args ...string) (string, error) {
		switch {
		case len(args) > 0 && args[0] == "mail":
			return `{"result":[{"emailUid":"mail-uid"}]}`, nil
		case len(args) > 0 && args[0] == "contact":
			return `{"result":[{"openDingTalkId":"open-self"}]}`, nil
		}
		return "{}", nil
	}
	svc := NewService(Options{Bin: "/fake/dws", Start: start, Run: run})
	svc.mu.Lock()
	svc.ctx = context.Background()
	svc.mu.Unlock()
	defer svc.stopAll()

	// Mark the OA source paused as SetPaused would (without the store).
	oa := svc.rt[SourceOA]
	oa.mu.Lock()
	oa.paused = true
	oa.mu.Unlock()
	oa.setAll(StatePaused, "")

	svc.Reconnect()
	waitFor(t, "im + mail listeners started", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return started["im"] >= 3
	})
	mu.Lock()
	oaStarts := started["oa"]
	mu.Unlock()
	if oaStarts != 0 {
		t.Fatalf("paused OA source started %d listeners", oaStarts)
	}

	svc.HaltForLogout()
	if st := svc.Source(SourceOA); st.State != StatePaused {
		t.Errorf("paused OA state = %q after halt, want %q", st.State, StatePaused)
	}
	if st := svc.Source(SourceIM); st.State != StateWaitingLogin {
		t.Errorf("im state = %q after halt, want %q", st.State, StateWaitingLogin)
	}

	svc.ResumeAfterLogin()
	waitFor(t, "im listeners restarted", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return started["im"] >= 6
	})
	mu.Lock()
	oaStarts = started["oa"]
	mu.Unlock()
	if oaStarts != 0 {
		t.Fatalf("paused OA source started %d listeners after resume, want 0", oaStarts)
	}
}
