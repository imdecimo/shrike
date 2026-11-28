package event

import (
	"encoding/json"
	"testing"
)

func TestDefaultRules(t *testing.T) {
	want := Rules{
		AttackPoints:         50,
		DefensePoints:        30,
		DownPenalty:          0,
		AttackMode:           "fixed",
		CheckerRetries:       2,
		CheckerGraceSeconds:  30,
		ShowOwnFlag:          true,
		SelfReset:            "off",
		MaxTeamSize:          4,
		TeardownDelaySeconds: 600,
	}
	if got := DefaultRules(); got != want {
		t.Fatalf("DefaultRules() = %+v, want %+v", got, want)
	}
}

func TestParseRulesMerge(t *testing.T) {
	got, err := ParseRules(json.RawMessage(`{"attack_points":80,"max_team_size":6,"show_own_flag":false}`))
	if err != nil {
		t.Fatalf("ParseRules: %v", err)
	}
	if got.AttackPoints != 80 {
		t.Errorf("attack_points = %d, want 80", got.AttackPoints)
	}
	if got.MaxTeamSize != 6 {
		t.Errorf("max_team_size = %d, want 6", got.MaxTeamSize)
	}
	if got.ShowOwnFlag {
		t.Error("show_own_flag = true, want false")
	}
	if got.DefensePoints != 30 || got.AttackMode != "fixed" || got.CheckerRetries != 2 {
		t.Errorf("unspecified fields not kept at defaults: %+v", got)
	}
}

func TestParseRulesEmptyUsesDefaults(t *testing.T) {
	for _, raw := range []json.RawMessage{nil, json.RawMessage("")} {
		got, err := ParseRules(raw)
		if err != nil {
			t.Fatalf("ParseRules(%q): %v", raw, err)
		}
		if got != DefaultRules() {
			t.Fatalf("ParseRules(%q) = %+v, want defaults", raw, got)
		}
	}
}

func TestParseRulesRejectsBadInput(t *testing.T) {
	cases := map[string]string{
		"not json":       `{`,
		"watchrongtype":  `{"attack_points":"many"}`,
		"attack_mode":    `{"attack_mode":"x"}`,
		"max_team_size":  `{"max_team_size":0}`,
		"self_reset":     `{"self_reset":"always"}`,
		"checker_retry":  `{"checker_retries":9}`,
		"teardown_delay": `{"teardown_delay_seconds":7200}`,
	}
	for name, raw := range cases {
		if _, err := ParseRules(json.RawMessage(raw)); err == nil {
			t.Errorf("%s: ParseRules(%s) accepted invalid rules", name, raw)
		}
	}
}

func TestRulesValidate(t *testing.T) {
	if err := DefaultRules().Validate(); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
	mutations := map[string]func(*Rules){
		"attack_points negative":   func(r *Rules) { r.AttackPoints = -1 },
		"attack_points huge":       func(r *Rules) { r.AttackPoints = 1001 },
		"defense_points negative":  func(r *Rules) { r.DefensePoints = -1 },
		"defense_points huge":      func(r *Rules) { r.DefensePoints = 1001 },
		"down_penalty negative":    func(r *Rules) { r.DownPenalty = -1 },
		"down_penalty huge":        func(r *Rules) { r.DownPenalty = 1001 },
		"attack_mode empty":        func(r *Rules) { r.AttackMode = "" },
		"checker_retries negative": func(r *Rules) { r.CheckerRetries = -1 },
		"checker_retries huge":     func(r *Rules) { r.CheckerRetries = 6 },
		"grace negative":           func(r *Rules) { r.CheckerGraceSeconds = -1 },
		"grace huge":               func(r *Rules) { r.CheckerGraceSeconds = 301 },
		"self_reset empty":         func(r *Rules) { r.SelfReset = "" },
		"max_team_size zero":       func(r *Rules) { r.MaxTeamSize = 0 },
		"max_team_size huge":       func(r *Rules) { r.MaxTeamSize = 11 },
		"teardown negative":        func(r *Rules) { r.TeardownDelaySeconds = -1 },
		"teardown huge":            func(r *Rules) { r.TeardownDelaySeconds = 3601 },
	}
	for name, mutate := range mutations {
		r := DefaultRules()
		mutate(&r)
		if err := r.Validate(); err == nil {
			t.Errorf("%s: Validate accepted %+v", name, r)
		}
	}
}

func TestRulesValidateAcceptsSplitMode(t *testing.T) {
	r := DefaultRules()
	r.AttackMode = "split"
	r.SelfReset = "cooldown"
	if err := r.Validate(); err != nil {
		t.Fatalf("split/cooldown must validate: %v", err)
	}
}
