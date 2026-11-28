package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
	"github.com/decimo/shrike/internal/worker"
)

type gameboxTestEnv struct {
	pool *pgxpool.Pool
	q    *db.Queries
	h    http.Handler
	svc  *gamebox.Service
	fake *gamebox.Fake
}

func newGameboxTestEnv(t *testing.T) gameboxTestEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	fake := gamebox.NewFake()
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: fake, Ports: gamebox.PortPool{Start: 48000, End: 48020},
		Concurrency: 2, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	h := New(Deps{
		Cfg:       config.Config{AppEnv: "development", PublicHost: "127.0.0.1"},
		Pool:      pool,
		Queries:   q,
		Gameboxes: svc,
		Preflight: preflight.Runner{Queries: q, PublicHost: "127.0.0.1"},
	})
	return gameboxTestEnv{pool: pool, q: q, h: h, svc: svc, fake: fake}
}

func (e gameboxTestEnv) drainJobs(t *testing.T) {
	t.Helper()
	w := worker.New(worker.Config{
		Pool: e.pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ID: "test", PollInterval: time.Millisecond, Concurrency: 1,
		Handlers: map[string]worker.Handler{
			gamebox.JobKindProvision: e.svc.HandleProvisionJob,
			gamebox.JobKindStop:      e.svc.HandleTeardownJob,
			gamebox.JobKindTeardown:  e.svc.HandleTeardownJob,
		},
	})
	for i := 0; i < 50; i++ {
		done, err := w.ProcessOne(context.Background())
		if err != nil {
			t.Fatalf("process job: %v", err)
		}
		if !done {
			return
		}
	}
	t.Fatalf("jobs did not drain")
}

func seedReadyEvent(t *testing.T, e gameboxTestEnv, teams int) (eventID int64, token, csrf string) {
	t.Helper()
	token, csrf, _ = newTestUserSession(t, e.pool, e.q, "root", "platform_admin")
	created := createTestEvent(t, e.h, token, csrf, map[string]any{"name": "M2 验收赛"})
	for i := 0; i < teams; i++ {
		insertTestTeam(t, e.pool, created.ID, "Team "+strconv.Itoa(i), "inv-"+strconv.Itoa(i), "approved")
	}
	insertTestTarget(t, e.pool, created.ID, "web", true)
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE events SET status='ready' WHERE id=$1`, created.ID); err != nil {
		t.Fatalf("mark ready: %v", err)
	}
	return created.ID, token, csrf
}

func listGameboxesJSON(t *testing.T, e gameboxTestEnv, eventID int64, token string) []gamebox.GameboxView {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet,
		"/api/admin/events/"+strconv.FormatInt(eventID, 10)+"/gameboxes", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list gameboxes status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Gameboxes []gamebox.GameboxView `json:"gameboxes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode gameboxes: %v body = %s", err, rec.Body.String())
	}
	return body.Gameboxes
}

func TestGameboxProvisionResetAndReconcileAPI(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 2)
	path := eventPath(eventID)

	rec := postJSONCSRF(t, e.h, path+"/gameboxes/provision", token, csrf, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("provision status = %d body = %s", rec.Code, rec.Body.String())
	}
	e.drainJobs(t)
	boxes := listGameboxesJSON(t, e, eventID, token)
	if len(boxes) != 2 {
		t.Fatalf("gameboxes = %d, want 2", len(boxes))
	}
	for _, box := range boxes {
		if box.Status != "running" || box.HostPort == nil {
			t.Fatalf("gamebox = %+v", box)
		}
	}

	before := boxes[0]
	rec = postJSONCSRF(t, e.h, "/api/admin/gameboxes/"+strconv.FormatInt(before.ID, 10)+"/reset", token, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset status = %d body = %s", rec.Code, rec.Body.String())
	}
	var reset gamebox.ResetResult
	if err := json.Unmarshal(rec.Body.Bytes(), &reset); err != nil {
		t.Fatalf("decode reset: %v", err)
	}
	if reset.ContainerID == before.ContainerID || reset.PortChanged {
		t.Fatalf("reset result = %+v, before = %+v", reset, before)
	}

	rec = postJSONCSRF(t, e.h, path+"/gameboxes/reconcile", token, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reconcile status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestGameboxAPIRBAC(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	if rec := postJSONCSRF(t, e.h, eventPath(eventID)+"/gameboxes/provision", token, csrf, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("provision status = %d body = %s", rec.Code, rec.Body.String())
	}
	e.drainJobs(t)
	boxes := listGameboxesJSON(t, e, eventID, token)
	if len(boxes) != 1 {
		t.Fatalf("gameboxes = %d, want 1", len(boxes))
	}

	refToken, refCSRF, refID := newTestUserSession(t, e.pool, e.q, "ref", "user")
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO event_staff (event_id, user_id, role) VALUES ($1,$2,'referee')`,
		eventID, refID); err != nil {
		t.Fatalf("add referee: %v", err)
	}
	refBoxes := listGameboxesJSON(t, e, eventID, refToken)
	if len(refBoxes) != 1 || refBoxes[0].ID != boxes[0].ID {
		t.Fatalf("referee gameboxes = %+v, want just %d", refBoxes, boxes[0].ID)
	}
	rec := postJSONCSRF(t, e.h, "/api/admin/gameboxes/"+strconv.FormatInt(boxes[0].ID, 10)+"/reset", refToken, refCSRF, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("referee reset status = %d body = %s", rec.Code, rec.Body.String())
	}

	memberToken, _, _ := newTestUserSession(t, e.pool, e.q, "outsider", "user")
	req := httptest.NewRequest(http.MethodGet,
		"/api/admin/events/"+strconv.FormatInt(eventID, 10)+"/gameboxes", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: memberToken})
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider list status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestTransitionEnqueuesLifecycleJobs(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	path := eventPath(eventID)

	rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "start"})
	if rec.Code != http.StatusOK {
		t.Fatalf("start status = %d body = %s", rec.Code, rec.Body.String())
	}
	var provisionJobs int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM jobs WHERE kind='gamebox.provision' AND (payload->>'event_id')::bigint=$1`,
		eventID).Scan(&provisionJobs); err != nil {
		t.Fatalf("count provision jobs: %v", err)
	}
	if provisionJobs != 1 {
		t.Fatalf("provision jobs = %d, want 1", provisionJobs)
	}
	e.drainJobs(t)
	if boxes := listGameboxesJSON(t, e, eventID, token); len(boxes) != 1 || boxes[0].Status != "running" {
		t.Fatalf("started gameboxes = %+v", boxes)
	}

	rec = postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "finish"})
	if rec.Code != http.StatusOK {
		t.Fatalf("finish status = %d body = %s", rec.Code, rec.Body.String())
	}
	var (
		stopJobID int64
		stopRunAt time.Time
		payload   []byte
	)
	if err := e.pool.QueryRow(context.Background(),
		`SELECT id, payload, run_at FROM jobs WHERE kind='gamebox.stop' AND (payload->>'event_id')::bigint=$1 ORDER BY id DESC LIMIT 1`,
		eventID).Scan(&stopJobID, &payload, &stopRunAt); err != nil {
		t.Fatalf("load teardown job: %v", err)
	}
	var teardown gamebox.TeardownPayload
	if err := json.Unmarshal(payload, &teardown); err != nil {
		t.Fatalf("decode teardown payload: %v", err)
	}
	if teardown.Remove {
		t.Fatalf("finish teardown payload = %+v, want remove=false", teardown)
	}
	// A stop enqueued by finish must be delayed by the event's teardown delay
	// (default 600s), never run immediately.
	if !stopRunAt.After(time.Now().Add(time.Minute)) {
		t.Fatalf("stop job run_at = %s, want at least a minute in the future", stopRunAt)
	}
	// The delayed stop job must not run immediately; archive cancels it and
	// enqueues an immediate remove job.
	rec = postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "archive"})
	if rec.Code != http.StatusOK {
		t.Fatalf("archive status = %d body = %s", rec.Code, rec.Body.String())
	}
	var stopStatus string
	if err := e.pool.QueryRow(context.Background(),
		`SELECT status FROM jobs WHERE id=$1`, stopJobID).Scan(&stopStatus); err != nil {
		t.Fatalf("load stop job status: %v", err)
	}
	if stopStatus != "canceled" {
		t.Fatalf("delayed stop job status = %q, want canceled", stopStatus)
	}
	e.drainJobs(t)
	if boxes := listGameboxesJSON(t, e, eventID, token); len(boxes) != 0 {
		t.Fatalf("archived gameboxes still visible: %+v", boxes)
	}
	var ports int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM port_allocations WHERE event_id=$1`, eventID).Scan(&ports); err != nil {
		t.Fatalf("count ports: %v", err)
	}
	if ports != 0 {
		t.Fatalf("archived ports = %d, want 0", ports)
	}
}

func TestRevertDraftRequiresReclaimedGameboxes(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	path := eventPath(eventID)
	if rec := postJSONCSRF(t, e.h, path+"/gameboxes/provision", token, csrf, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("provision status = %d", rec.Code)
	}
	e.drainJobs(t)

	rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "revert_draft"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("revert draft status = %d body = %s", rec.Code, rec.Body.String())
	}
}

// TestDeleteEventRequiresReclaimedGameboxes covers the delete-side guard: an
// archived event that still has active gameboxes cannot be dropped.
func TestDeleteEventRequiresReclaimedGameboxes(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	path := eventPath(eventID)
	if rec := postJSONCSRF(t, e.h, path+"/gameboxes/provision", token, csrf, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("provision status = %d", rec.Code)
	}
	e.drainJobs(t)
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE events SET status='archived' WHERE id=$1`, eventID); err != nil {
		t.Fatalf("mark archived: %v", err)
	}

	req := httptest.NewRequest(http.MethodDelete, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete archived event status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode delete error: %v body = %s", err, rec.Body.String())
	}
	if body.Error.Code != "gameboxes_exist" {
		t.Fatalf("delete error code = %q body = %s", body.Error.Code, rec.Body.String())
	}
}
