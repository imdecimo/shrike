package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/decimo/shrike/internal/gamebox"
)

// TestM2Flow walks create → target → import → preflight → ready → provision →
// reset → start → finish → archive through the real router, real database and
// fake Docker runtime.
func TestM2Flow(t *testing.T) {
	e := newGameboxTestEnv(t)
	token, csrf, _ := newTestUserSession(t, e.pool, e.q, "root", "platform_admin")
	created := createTestEvent(t, e.h, token, csrf, map[string]any{"name": "M2 Flow"})
	path := eventPath(created.ID)

	rec := postJSONCSRF(t, e.h, path+"/targets", token, csrf, map[string]any{
		"name": "web", "image": "nginx:latest", "internal_port": 80,
		"flag_delivery": "none", "checker_type": "builtin_http",
		"checker_config": map[string]any{
			"url": "http://{host}:{port}/", "method": "GET",
			"expected_status": []int{200}, "timeout_ms": 1000,
		},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create target status = %d body = %s", rec.Code, rec.Body.String())
	}

	const roster = importCSVHeader +
		"Blue Team,CS,alice,\n" +
		"Red Team,EE,bob,\n"
	rec = postCSV(t, e.h, path+"/teams/import", token, csrf, "text/csv", roster)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import status = %d body = %s", rec.Code, rec.Body.String())
	}

	for _, step := range []struct{ action, status string }{
		{"preflight", "preflight"},
		{"ready", "ready"},
	} {
		rec = postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": step.action})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d body = %s", step.action, rec.Code, rec.Body.String())
		}
		var ev eventJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &ev); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		if ev.Status != step.status {
			t.Fatalf("%s status = %q, want %q", step.action, ev.Status, step.status)
		}
	}

	rec = postJSONCSRF(t, e.h, path+"/gameboxes/provision", token, csrf, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("provision status = %d body = %s", rec.Code, rec.Body.String())
	}
	e.drainJobs(t)
	boxes := listGameboxesJSON(t, e, created.ID, token)
	if len(boxes) != 2 {
		t.Fatalf("gameboxes = %d, want 2", len(boxes))
	}

	rec = postJSONCSRF(t, e.h, "/api/admin/gameboxes/"+strconv.FormatInt(boxes[0].ID, 10)+"/reset", token, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset status = %d body = %s", rec.Code, rec.Body.String())
	}
	var reset gamebox.ResetResult
	if err := json.Unmarshal(rec.Body.Bytes(), &reset); err != nil {
		t.Fatalf("decode reset: %v", err)
	}
	if reset.PortChanged {
		t.Fatalf("reset changed the port: %+v", reset)
	}
	createdContainers := e.fake.CreateCalls()

	if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "start"}); rec.Code != http.StatusOK {
		t.Fatalf("start status = %d body = %s", rec.Code, rec.Body.String())
	}
	e.drainJobs(t)
	if got := e.fake.CreateCalls(); got != createdContainers {
		t.Fatalf("start re-provisioned containers: create calls %d -> %d", createdContainers, got)
	}

	for _, action := range []string{"finish", "archive"} {
		if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": action}); rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d body = %s", action, rec.Code, rec.Body.String())
		}
	}
	e.drainJobs(t)
	if boxes := listGameboxesJSON(t, e, created.ID, token); len(boxes) != 0 {
		t.Fatalf("archived gameboxes = %+v", boxes)
	}
	var ports int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM port_allocations WHERE event_id=$1`, created.ID).Scan(&ports); err != nil {
		t.Fatalf("count ports: %v", err)
	}
	if ports != 0 {
		t.Fatalf("ports left = %d", ports)
	}
	var auditCount int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE event_id=$1 AND action IN ('gamebox.created','gamebox.reset')`,
		created.ID).Scan(&auditCount); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	if auditCount < 3 {
		t.Fatalf("audit rows = %d, want >= 3", auditCount)
	}
}
