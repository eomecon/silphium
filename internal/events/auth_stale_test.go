package events

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

// TestAuthStaleFollowsListenerAuthFailure: a listener that reports dws refused
// the stored login (expired login that cannot refresh) and exits parks the
// source in StateWaitingLogin, which AuthStale reports so the integrations page
// can ask for a fresh login. A logout halt is not a stale login.
func TestAuthStaleFollowsListenerAuthFailure(t *testing.T) {
	var mu sync.Mutex
	var procs []*fakeProcess
	start := func(name string, args ...string) (process, error) {
		p := newFakeProcess()
		mu.Lock()
		procs = append(procs, p)
		mu.Unlock()
		return p, nil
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

	if svc.AuthStale() {
		t.Fatal("fresh service must not report a stale login")
	}
	svc.Reconnect()
	waitFor(t, "all 5 listeners started", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(procs) == 5
	})
	if svc.AuthStale() {
		t.Fatal("listeners starting must not report a stale login")
	}

	mu.Lock()
	p := procs[0]
	mu.Unlock()
	_, _ = fmt.Fprintln(p.stderrW, "Error: 旧版登录态已无法由当前认证服务刷新，请重新运行 dws auth login 完成一次重新授权")
	p.finish()

	waitFor(t, "listener auth failure flagged", func() bool { return svc.AuthStale() })

	// A logout halt also parks listeners in StateWaitingLogin but is the
	// user's own action, not a stale login.
	svc.HaltForLogout()
	if svc.AuthStale() {
		t.Fatal("logout halt must not report a stale login")
	}
}
