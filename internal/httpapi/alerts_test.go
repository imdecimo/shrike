package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestAlertsReadScopedToStaff(t *testing.T) {
	env := newAuditEnv(t)
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO anti_cheat_alerts (event_id,rule,severity,subject,detail)
		 VALUES ($1,'shared_flag','warning','flag:1:2','{"teams":3}')`, env.eventID); err != nil {
		t.Fatalf("alert: %v", err)
	}
	// A same-rule row on another event: a dropped event_id filter would surface it.
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO anti_cheat_alerts (event_id,rule,severity,subject,detail)
		 VALUES ($1,'shared_flag','warning','flag:9:9','{"teams":2}')`, env.otherEventID); err != nil {
		t.Fatalf("other alert: %v", err)
	}
	path := "/api/admin/events/" + itoa(env.eventID) + "/alerts"
	rec := env.get(t, path, env.refToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("referee alerts = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Alerts []alertView `json:"alerts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Alerts) != 1 || body.Alerts[0].Rule != "shared_flag" {
		t.Fatalf("alerts = %+v", body.Alerts)
	}
	if body.Alerts[0].Subject != "flag:1:2" {
		t.Fatalf("subject = %q, want flag:1:2", body.Alerts[0].Subject)
	}
	detail, err := json.Marshal(body.Alerts[0].Detail)
	if err != nil {
		t.Fatalf("detail marshal: %v", err)
	}
	if string(detail) != `{"teams":3}` {
		t.Fatalf("detail = %s, want {\"teams\":3}", detail)
	}
	for _, alert := range body.Alerts {
		if alert.EventID != env.eventID {
			t.Fatalf("alert %d leaked event %d, want %d", alert.ID, alert.EventID, env.eventID)
		}
	}
	if rec := env.get(t, path, env.playerTok); rec.Code != http.StatusForbidden {
		t.Fatalf("player alerts = %d, want 403", rec.Code)
	}
	if rec := env.get(t, path+"?limit=0", env.refToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("limit=0 = %d, want 400", rec.Code)
	}
	if rec := env.get(t, path+"?limit=201", env.refToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("limit=201 = %d, want 400", rec.Code)
	}
}
