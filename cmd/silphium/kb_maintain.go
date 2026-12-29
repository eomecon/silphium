package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/kb"
	"github.com/eomecon/silphium/internal/service"
)

// kbMaintainConfig turns the TOML-shaped service config into the typed config
// the kb scheduler consumes. Unset numeric fields fall back to defaults.
func kbMaintainConfig(c service.KBMaintainConfig) kb.MaintainConfig {
	cfg := kb.DefaultMaintainConfig()
	cfg.Apply = c.Apply
	if d, err := time.ParseDuration(strings.TrimSpace(c.Interval)); err == nil && d > 0 {
		cfg.Interval = d
	}
	cfg.At = strings.TrimSpace(c.At)
	if c.AgeDays > 0 {
		cfg.AgeDays = c.AgeDays
	}
	if c.CandidateTTLDays > 0 {
		cfg.CandidateTTLDays = c.CandidateTTLDays
	}
	cfg.Expire = c.Expire
	cfg.Decay = c.Decay
	if c.DecayRatePerDay > 0 {
		cfg.DecayRatePerDay = c.DecayRatePerDay
	}
	if c.DecayFloor > 0 {
		cfg.DecayFloor = c.DecayFloor
	}
	if c.DecayMaxStep > 0 {
		cfg.DecayMaxStep = c.DecayMaxStep
	}
	if d, err := time.ParseDuration(strings.TrimSpace(c.Timeout)); err == nil && d > 0 {
		cfg.Timeout = d
	}
	return cfg
}

// startKBMaintainer wires the periodic kb maintain task into the gateway
// process. It returns nil when disabled or when the schedule is invalid; the
// gateway keeps running either way.
func startKBMaintainer(ctx context.Context, svc *kb.Service, c service.KBMaintainConfig) *kb.Scheduler {
	if !c.Enabled {
		return nil
	}
	cfg := kbMaintainConfig(c)
	sched := kb.NewScheduler(svc, cfg)
	if err := sched.Start(ctx); err != nil {
		fmt.Printf("gateway: kb maintain disabled (%v)\n", err)
		return nil
	}
	when := fmt.Sprintf("every %s", cfg.Interval)
	if cfg.At != "" {
		when = "daily at " + cfg.At
	}
	mode := "dry-run"
	if cfg.Apply {
		mode = "apply"
	}
	fmt.Printf("gateway: kb maintain scheduled (%s, %s)\n", when, mode)
	return sched
}
