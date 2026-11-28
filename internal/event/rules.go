package event

import (
	"encoding/json"
	"fmt"
)

type Rules struct {
	AttackPoints         int    `json:"attack_points"`
	DefensePoints        int    `json:"defense_points"`
	DownPenalty          int    `json:"down_penalty"`
	AttackMode           string `json:"attack_mode"`
	CheckerRetries       int    `json:"checker_retries"`
	CheckerGraceSeconds  int    `json:"checker_grace_seconds"`
	ShowOwnFlag          bool   `json:"show_own_flag"`
	SelfReset            string `json:"self_reset"`
	MaxTeamSize          int    `json:"max_team_size"`
	TeardownDelaySeconds int    `json:"teardown_delay_seconds"`
}

func DefaultRules() Rules {
	return Rules{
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
}

func ParseRules(raw json.RawMessage) (Rules, error) {
	r := DefaultRules()
	if len(raw) == 0 {
		return r, nil
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return Rules{}, fmt.Errorf("rules: %w", err)
	}
	if err := r.Validate(); err != nil {
		return Rules{}, err
	}
	return r, nil
}

func (r Rules) Validate() error {
	if r.AttackPoints < 0 || r.AttackPoints > 1000 {
		return fmt.Errorf("attack_points must be 0-1000")
	}
	if r.DefensePoints < 0 || r.DefensePoints > 1000 {
		return fmt.Errorf("defense_points must be 0-1000")
	}
	if r.DownPenalty < 0 || r.DownPenalty > 1000 {
		return fmt.Errorf("down_penalty must be 0-1000")
	}
	if r.AttackMode != "fixed" && r.AttackMode != "split" {
		return fmt.Errorf("attack_mode must be fixed or split")
	}
	if r.CheckerRetries < 0 || r.CheckerRetries > 5 {
		return fmt.Errorf("checker_retries must be 0-5")
	}
	if r.CheckerGraceSeconds < 0 || r.CheckerGraceSeconds > 300 {
		return fmt.Errorf("checker_grace_seconds must be 0-300")
	}
	if r.SelfReset != "off" && r.SelfReset != "cooldown" {
		return fmt.Errorf("self_reset must be off or cooldown")
	}
	if r.MaxTeamSize < 1 || r.MaxTeamSize > 10 {
		return fmt.Errorf("max_team_size must be 1-10")
	}
	if r.TeardownDelaySeconds < 0 || r.TeardownDelaySeconds > 3600 {
		return fmt.Errorf("teardown_delay_seconds must be 0-3600")
	}
	return nil
}
