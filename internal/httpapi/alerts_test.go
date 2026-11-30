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
	if rec := env.get(t, path, env.playerTok); rec.Code != http.StatusForbidden {
		t.Fatalf("player alerts = %d, want 403", rec.Code)
	}
	if rec := env.get(t, path+"?limit=0", env.refToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("limit=0 = %d, want 400", rec.Code)
	}
}
