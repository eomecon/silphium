package main

import (
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/service"
)

func TestKBMaintainConfigMapping(t *testing.T) {
	cfg := kbMaintainConfig(service.KBMaintainConfig{
		Apply:            true,
		Interval:         "6h",
		At:               "",
		AgeDays:          45,
		CandidateTTLDays: 14,
		Expire:           true,
		Decay:            false,
		DecayRatePerDay:  0.01,
		DecayFloor:       0.1,
		DecayMaxStep:     0.3,
		Timeout:          "2m",
	})
	if !cfg.Apply || cfg.Interval != 6*time.Hour || cfg.AgeDays != 45 || cfg.CandidateTTLDays != 14 {
		t.Fatalf("mapped config = %+v", cfg)
	}
	if !cfg.Expire || cfg.Decay {
		t.Fatalf("mapped switches = expire:%v decay:%v", cfg.Expire, cfg.Decay)
	}
	if cfg.DecayRatePerDay != 0.01 || cfg.DecayFloor != 0.1 || cfg.DecayMaxStep != 0.3 || cfg.Timeout != 2*time.Minute {
		t.Fatalf("mapped decay/timeout = %+v", cfg)
	}

	// Unset durations fall back to defaults instead of zero values.
	fallback := kbMaintainConfig(service.KBMaintainConfig{Expire: true, Decay: true})
	if fallback.Interval != 24*time.Hour || fallback.Timeout != 5*time.Minute || fallback.CandidateTTLDays != 30 {
		t.Fatalf("fallback config = %+v", fallback)
	}
}

func TestStartKBMaintainerDisabled(t *testing.T) {
	if s := startKBMaintainer(t.Context(), nil, service.KBMaintainConfig{}); s != nil {
		t.Fatal("disabled maintainer must not start")
	}
}
