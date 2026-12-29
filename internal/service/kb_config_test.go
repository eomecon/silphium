package service

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultKBConfig(t *testing.T) {
	cfg := DefaultConfig()
	m := cfg.KB.Maintain
	if m.Enabled {
		t.Fatal("kb maintain must be disabled by default")
	}
	if m.Apply {
		t.Fatal("kb maintain must be dry-run by default")
	}
	if m.Interval != "24h" || m.At != "" {
		t.Fatalf("schedule defaults = interval %q at %q", m.Interval, m.At)
	}
	if m.AgeDays != 30 || m.CandidateTTLDays != 30 {
		t.Fatalf("windows = age %d ttl %d", m.AgeDays, m.CandidateTTLDays)
	}
	if !m.Expire || !m.Decay {
		t.Fatalf("steps default = expire %v decay %v, want both on", m.Expire, m.Decay)
	}
	if m.DecayRatePerDay != 0.005 || m.DecayFloor != 0.05 || m.DecayMaxStep != 0.2 {
		t.Fatalf("decay defaults = %v/%v/%v", m.DecayRatePerDay, m.DecayFloor, m.DecayMaxStep)
	}
	if err := cfg.KB.Validate(); err != nil {
		t.Fatalf("default KB config invalid: %v", err)
	}
}

func TestKBConfigValidateRejectsBadValues(t *testing.T) {
	cases := map[string]func(*KBMaintainConfig){
		"interval": func(m *KBMaintainConfig) { m.Interval = "soon" },
		"at":       func(m *KBMaintainConfig) { m.At = "24:00" },
		"timeout":  func(m *KBMaintainConfig) { m.Timeout = "-1s" },
		"age_days": func(m *KBMaintainConfig) { m.AgeDays = 400 },
		"ttl_days": func(m *KBMaintainConfig) { m.CandidateTTLDays = 4000 },
		"rate":     func(m *KBMaintainConfig) { m.DecayRatePerDay = 1.5 },
		"floor":    func(m *KBMaintainConfig) { m.DecayFloor = 1 },
		"max_step": func(m *KBMaintainConfig) { m.DecayMaxStep = -0.1 },
	}
	for name, mutate := range cases {
		cfg := DefaultConfig()
		mutate(&cfg.KB.Maintain)
		if err := cfg.KB.Validate(); err == nil {
			t.Fatalf("%s: Validate accepted %+v", name, cfg.KB.Maintain)
		}
	}
}

func TestLoadConfigReadsKBMaintain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	body := `[db]
bind = "127.0.0.1:20180"
[gateway]
port = 20188
[kb.maintain]
enabled = true
apply = true
at = "03:30"
candidate_ttl_days = 14
decay = false
`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	m := cfg.KB.Maintain
	if !m.Enabled || !m.Apply || m.At != "03:30" || m.CandidateTTLDays != 14 || m.Decay {
		t.Fatalf("loaded kb.maintain = %+v", m)
	}
	if !m.Expire || m.DecayFloor != 0.05 {
		t.Fatalf("unspecified fields should keep defaults: %+v", m)
	}
}
