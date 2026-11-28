package preflight

import (
	"context"
	"fmt"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/store/db"
)

type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

type Check struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	// Warning marks a check that passes but deserves attention; AllOK ignores it.
	Warning bool   `json:"warning,omitempty"`
	Message string `json:"message"`
}

// Probe runs the optional live checks (image, container, checker) for one
// target. When Runner.Probe is nil, preflight stays config-only.
type Probe interface {
	CheckTarget(ctx context.Context, t db.Target) []Check
}

// Runner collects configuration checks and, when a probe is wired, live
// smoke checks against a temporary container.
type Runner struct {
	Queries    *db.Queries
	CheckerDir string
	PublicHost string
	// ValidateTarget is injected by the caller. Task 3 wires nil (skip target
	// validation) and Task 7 replaces it with target.ValidateDB.
	ValidateTarget func(db.Target) []FieldError
	// Probe is optional; nil preserves config-only preflight.
	Probe Probe
}

func (r Runner) Run(ctx context.Context, eventID int64) ([]Check, error) {
	ev, err := r.Queries.GetEvent(ctx, eventID)
	if err != nil {
		return nil, err
	}
	checks := []Check{{Name: "event", OK: true, Message: ev.Name}}
	if ev.Status == string(event.StatusArchived) {
		return append(checks, Check{Name: "event_status", OK: false, Message: "赛事已归档"}), nil
	}
	if r.PublicHost == "" {
		checks = append(checks, Check{Name: "public_host", OK: false, Message: "PUBLIC_HOST 未配置"})
	} else {
		checks = append(checks, Check{Name: "public_host", OK: true, Message: r.PublicHost})
	}

	targets, err := r.Queries.ListTargetsByEvent(ctx, eventID)
	if err != nil {
		return nil, err
	}
	enabledCount, err := r.Queries.CountTargetsByEventEnabled(ctx, eventID)
	if err != nil {
		return nil, err
	}
	if enabledCount == 0 {
		checks = append(checks, Check{Name: "targets", OK: false, Message: "至少需要一个启用的靶机"})
	} else {
		checks = append(checks, Check{
			Name:    "targets",
			OK:      true,
			Message: fmt.Sprintf("%d/%d 个靶机已启用", enabledCount, len(targets)),
		})
	}
	for _, t := range targets {
		if !t.Enabled {
			continue
		}
		var fieldErrs []FieldError
		if r.ValidateTarget != nil {
			fieldErrs = r.ValidateTarget(t)
		}
		if len(fieldErrs) > 0 {
			checks = append(checks, Check{
				Name:    "target:" + t.Name,
				OK:      false,
				Message: fieldErrs[0].Field + ": " + fieldErrs[0].Message,
			})
		} else {
			checks = append(checks, Check{Name: "target:" + t.Name, OK: true, Message: "ok"})
			if r.Probe != nil {
				checks = append(checks, r.Probe.CheckTarget(ctx, t)...)
			}
		}
		// A target that delivers no flag cannot earn attack points; it is legal
		// configuration, so this only warns and never fails the report.
		if t.FlagDelivery == "none" {
			checks = append(checks, Check{
				Name:    "target:" + t.Name + ":flag_delivery",
				OK:      true,
				Warning: true,
				Message: "未交付 Flag（不推荐）",
			})
		}
	}

	approved, err := r.Queries.CountApprovedTeamsByEvent(ctx, eventID)
	if err != nil {
		return nil, err
	}
	if approved == 0 {
		checks = append(checks, Check{Name: "teams", OK: false, Message: "至少需要一支已批准队伍"})
	} else {
		checks = append(checks, Check{Name: "teams", OK: true, Message: fmt.Sprintf("%d 支队伍", approved)})
	}
	return checks, nil
}

func AllOK(checks []Check) bool {
	for _, c := range checks {
		if !c.OK {
			return false
		}
	}
	return true
}
