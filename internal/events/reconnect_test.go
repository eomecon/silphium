package events

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestSetBinAndReconnectRestartsListeners(t *testing.T) {
	var mu sync.Mutex
	var startedBins []string
	start := func(name string, args ...string) (process, error) {
		mu.Lock()
		startedBins = append(startedBins, name)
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
	svc := NewService(Options{Bin: "/old/dws", Start: start, Run: run})
	svc.mu.Lock()
	svc.ctx = context.Background()
	svc.mu.Unlock()
	defer svc.stopAll()

	svc.SetBin("/new/dws")
	if got := svc.binPath(); got != "/new/dws" {
		t.Fatalf("binPath = %q, want /new/dws", got)
	}
	svc.SetBin("  ")
	if got := svc.binPath(); got != "/new/dws" {
		t.Fatalf("blank SetBin must be ignored, binPath = %q", got)
	}

	svc.Reconnect()

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(startedBins)
		mu.Unlock()
		if n >= 5 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	bins := append([]string{}, startedBins...)
	mu.Unlock()
	if len(bins) != 5 {
		t.Fatalf("started %d listeners, want 5: %v", len(bins), bins)
	}
	for i, bin := range bins {
		if bin != "/new/dws" {
			t.Errorf("listener %d started with %q, want /new/dws", i, bin)
		}
	}
	svc.mu.Lock()
	selfID, mailUID := svc.selfID, svc.mailUID
	svc.mu.Unlock()
	if selfID != "open-self" || mailUID != "mail-uid" {
		t.Errorf("resolved self=%q mail=%q, want open-self / mail-uid", selfID, mailUID)
	}
}
