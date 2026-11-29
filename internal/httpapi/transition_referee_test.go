package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/decimo/shrike/internal/store/db"
)

func eventStatusOf(t *testing.T, e gameboxTestEnv, eventID int64) string {
	t.Helper()
	var status string
	if err := e.pool.QueryRow(context.Background(), `SELECT status FROM events WHERE id=$1`, eventID).Scan(&status); err != nil {
		t.Fatalf("load event status: %v", err)
	}
	return status
}

func TestRefereeCanPauseAndResumeButNotFinish(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, adminToken, adminCSRF := seedReadyEvent(t, e, 1)
	path := eventPath(eventID)
	if rec := postJSONCSRF(t, e.h, path+"/transition", adminToken, adminCSRF, map[string]any{"action": "start"}); rec.Code != http.StatusOK {
		t.Fatalf("admin start status = %d body = %s", rec.Code, rec.Body.String())
	}

	refToken, refCSRF, refID := newTestUserSession(t, e.pool, e.q, "referee", "user")
	if err := e.q.UpsertEventStaff(context.Background(), db.UpsertEventStaffParams{EventID: eventID, UserID: refID, Role: "referee"}); err != nil {
		t.Fatalf("UpsertEventStaff: %v", err)
	}

	if rec := postJSONCSRF(t, e.h, path+"/transition", refToken, refCSRF, map[string]any{"action": "pause"}); rec.Code != http.StatusOK {
		t.Fatalf("referee pause status = %d body = %s", rec.Code, rec.Body.String())
	}
	if status := eventStatusOf(t, e, eventID); status != "paused" {
		t.Fatalf("status after referee pause = %q, want paused", status)
	}

	if rec := postJSONCSRF(t, e.h, path+"/transition", refToken, refCSRF, map[string]any{"action": "resume"}); rec.Code != http.StatusOK {
		t.Fatalf("referee resume status = %d body = %s", rec.Code, rec.Body.String())
	}
	if status := eventStatusOf(t, e, eventID); status != "running" {
		t.Fatalf("status after referee resume = %q, want running", status)
	}

	rec := postJSONCSRF(t, e.h, path+"/transition", refToken, refCSRF, map[string]any{"action": "finish"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("referee finish status = %d body = %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "forbidden" {
		t.Fatalf("referee finish error code = %q, want forbidden", code)
	}
	if !strings.Contains(rec.Body.String(), "裁判只能暂停或恢复比赛") {
		t.Fatalf("referee finish body = %s", rec.Body.String())
	}
	if status := eventStatusOf(t, e, eventID); status != "running" {
		t.Fatalf("status after forbidden finish = %q, want running", status)
	}
}
