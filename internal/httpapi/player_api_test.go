package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

type playerAPIEnv struct {
	pool    *pgxpool.Pool
	h       http.Handler
	eventID int64
	token   string
	csrf    string
	userID  int64
}

func newPlayerAPIEnv(t *testing.T, status string) playerAPIEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{
		Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,registration_mode,round_duration_seconds)
		 VALUES ('play','screen-play',$1,'open_approval',300) RETURNING id`, status).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	token, csrf, userID := newTestUserSession(t, pool, q, "player", "user")
	return playerAPIEnv{pool: pool, h: h, eventID: eventID, token: token, csrf: csrf, userID: userID}
}

func (e playerAPIEnv) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.token})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestPlayerEventVisibleDuringRegistration(t *testing.T) {
	env := newPlayerAPIEnv(t, "registration")
	rec := env.get(t, "/api/player/event")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body playerEventView
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.ID != env.eventID || body.Status != "registration" || body.RegistrationMode != "open_approval" {
		t.Fatalf("event = %+v", body)
	}
	if body.RoundDurationSeconds != 300 {
		t.Fatalf("round duration = %d", body.RoundDurationSeconds)
	}
}

func TestPlayerEventVisibleAfterFinish(t *testing.T) {
	env := newPlayerAPIEnv(t, "finished")
	rec := env.get(t, "/api/player/event")
	if rec.Code != http.StatusOK {
		t.Fatalf("finished status = %d: %s", rec.Code, rec.Body.String())
	}
	var body playerEventView
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.ID != env.eventID || body.Status != "finished" {
		t.Fatalf("finished event = %+v", body)
	}

	// A newer ready event must not shadow the running one the players are in.
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx, `UPDATE events SET status='running' WHERE id=$1`, env.eventID); err != nil {
		t.Fatalf("start event: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO events (name,screen_token,status,registration_mode,round_duration_seconds)
		 VALUES ('next','screen-next','ready','open_approval',300)`); err != nil {
		t.Fatalf("insert newer event: %v", err)
	}
	rec = env.get(t, "/api/player/event")
	if rec.Code != http.StatusOK {
		t.Fatalf("running status = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.ID != env.eventID || body.Status != "running" {
		t.Fatalf("running event = %+v, want id %d", body, env.eventID)
	}
}

func TestPlayerTeamCreateAndRead(t *testing.T) {
	env := newPlayerAPIEnv(t, "registration")
	rec := env.get(t, "/api/player/team")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var empty struct {
		Team *teamResponse `json:"team"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &empty); err != nil || empty.Team != nil {
		t.Fatalf("empty team = %+v err = %v", empty, err)
	}

	created := postJSONCSRF(t, env.h, "/api/teams", env.token, env.csrf,
		map[string]any{"event_id": env.eventID, "name": "Blue", "affiliation": "ACME"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create team = %d: %s", created.Code, created.Body.String())
	}
	rec = env.get(t, "/api/player/team")
	var body struct {
		Team *teamResponse `json:"team"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Team == nil || body.Team.Name != "Blue" || body.Team.Status != "pending" || body.Team.MemberCount != 1 {
		t.Fatalf("team = %+v", body.Team)
	}
}

func TestPlayerSubmissionsAreTyped(t *testing.T) {
	env := newPlayerAPIEnv(t, "running")
	ctx := context.Background()
	var teamID, targetID, roundID, gameboxID int64
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-blue','approved') RETURNING id`,
		env.eventID).Scan(&teamID); err != nil {
		t.Fatalf("team: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,'captain')`,
		teamID, env.userID, env.eventID); err != nil {
		t.Fatalf("member: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,'shop','img',80) RETURNING id`,
		env.eventID).Scan(&targetID); err != nil {
		t.Fatalf("target: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`,
		env.eventID).Scan(&roundID); err != nil {
		t.Fatalf("round: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
		env.eventID, teamID, targetID).Scan(&gameboxID); err != nil {
		t.Fatalf("gamebox: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO flag_submissions (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid,points)
		 VALUES ($1,$2,$3,$4,'\x0102'::bytea,true,50)`,
		env.eventID, roundID, teamID, gameboxID); err != nil {
		t.Fatalf("submission: %v", err)
	}

	rec := env.get(t, "/api/me/submissions")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	entries, ok := body["submissions"].([]any)
	if !ok || len(entries) != 1 {
		t.Fatalf("submissions = %+v", body["submissions"])
	}
	row, ok := entries[0].(map[string]any)
	if !ok {
		t.Fatalf("submission = %+v", entries[0])
	}
	gotKeys := make([]string, 0, len(row))
	for key := range row {
		gotKeys = append(gotKeys, key)
	}
	sort.Strings(gotKeys)
	wantKeys := []string{"created_at", "id", "is_valid", "points", "reason", "round_seq", "target_name", "victim_team_name"}
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("submission keys = %v, want %v", gotKeys, wantKeys)
	}
	if row["round_seq"] != float64(1) || row["target_name"] != "shop" || row["points"] != float64(50) || row["victim_team_name"] != "Blue" {
		t.Fatalf("submission = %v", row)
	}
}

func TestRoundAdjustmentsReadOnlyForReferee(t *testing.T) {
	env := newPlayerAPIEnv(t, "running")
	ctx := context.Background()
	var roundID, teamID int64
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`, env.eventID).Scan(&roundID); err != nil {
		t.Fatalf("round: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-blue','approved') RETURNING id`,
		env.eventID).Scan(&teamID); err != nil {
		t.Fatalf("team: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO score_adjustments (event_id,team_id,round_id,points,reason) VALUES ($1,$2,$3,15,'补偿')`,
		env.eventID, teamID, roundID); err != nil {
		t.Fatalf("adjustment: %v", err)
	}

	path := "/api/admin/events/" + strconv.FormatInt(env.eventID, 10) + "/rounds/1/adjustments"
	rec := env.get(t, path)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("player adjustment read = %d, want 403", rec.Code)
	}

	refToken, _, refID := newTestUserSession(t, env.pool, db.New(env.pool), "ref", "user")
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO event_staff (event_id,user_id,role) VALUES ($1,$2,'referee')`, env.eventID, refID); err != nil {
		t.Fatalf("staff: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: refToken})
	rec = httptest.NewRecorder()
	env.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("referee adjustment read = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Adjustments []scoreAdjustmentView `json:"adjustments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Adjustments) != 1 || body.Adjustments[0].Points != 15 {
		t.Fatalf("adjustments = %+v", body.Adjustments)
	}
}

func TestPlayerBatchSubmit(t *testing.T) {
	env := newPlayerEnv(t)
	rec := postJSONCSRF(t, env.h, "/api/submissions/batch", env.redTok, env.redCSRF,
		map[string]any{"flags": []string{env.blueFlag, "nope"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("batch status = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Results []batchSubmissionResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Results) != 2 {
		t.Fatalf("results = %+v", body.Results)
	}
	if !body.Results[0].Accepted || body.Results[0].Points != 50 {
		t.Fatalf("first result = %+v", body.Results[0])
	}
	if body.Results[1].Accepted || body.Results[1].Code != "invalid_format" {
		t.Fatalf("second result = %+v", body.Results[1])
	}
	if containsFold(rec.Body.String(), "flag{") {
		t.Fatalf("batch response echoed a flag: %s", rec.Body.String())
	}
}

func TestPlayerBatchSubmitRejectsBadFlagCounts(t *testing.T) {
	env := newPlayerEnv(t)
	for _, count := range []int{0, 51} {
		flags := make([]string, count)
		for i := range flags {
			flags[i] = "flag{x}"
		}
		rec := postJSONCSRF(t, env.h, "/api/submissions/batch", env.redTok, env.redCSRF,
			map[string]any{"flags": flags})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%d flags status = %d: %s", count, rec.Code, rec.Body.String())
		}
		if got := errorCode(t, rec); got != "bad_flags" {
			t.Fatalf("%d flags code = %q: %s", count, got, rec.Body.String())
		}
	}
}

func TestPlayerBatchSubmitReportsClosedPerFlag(t *testing.T) {
	env := newPlayerEnv(t)
	if _, err := env.pool.Exec(context.Background(),
		`UPDATE events SET status='paused' WHERE id=$1`, env.eventID); err != nil {
		t.Fatalf("pause: %v", err)
	}
	rec := postJSONCSRF(t, env.h, "/api/submissions/batch", env.redTok, env.redCSRF,
		map[string]any{"flags": []string{env.blueFlag, "nope"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("batch status = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Results []batchSubmissionResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Results) != 2 {
		t.Fatalf("results = %+v", body.Results)
	}
	for i, result := range body.Results {
		if result.Accepted || result.Code != "closed" {
			t.Fatalf("result %d = %+v, want closed", i, result)
		}
	}
}

func TestPlayerSelfResetRespectsRuleAndCooldown(t *testing.T) {
	env := newPlayerEnv(t)
	ctx := context.Background()
	var gameboxID int64
	if err := env.pool.QueryRow(ctx,
		`SELECT g.id FROM gameboxes g JOIN teams t ON t.id=g.team_id WHERE t.name='Red'`).Scan(&gameboxID); err != nil {
		t.Fatalf("red gamebox: %v", err)
	}
	var redUserID int64
	if err := env.pool.QueryRow(ctx,
		`SELECT m.user_id FROM team_members m JOIN teams t ON t.id=m.team_id WHERE t.name='Red'`).Scan(&redUserID); err != nil {
		t.Fatalf("red user: %v", err)
	}
	path := "/api/me/gameboxes/" + strconv.FormatInt(gameboxID, 10) + "/reset"

	rec := postJSONCSRF(t, env.h, path, env.redTok, env.redCSRF, nil)
	if rec.Code != http.StatusForbidden || !containsFold(rec.Body.String(), "self_reset_disabled") {
		t.Fatalf("self reset off = %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := env.pool.Exec(ctx, `UPDATE events SET rules='{"self_reset":"cooldown"}'::jsonb WHERE id=$1`, env.eventID); err != nil {
		t.Fatalf("enable self reset: %v", err)
	}
	rec = postJSONCSRF(t, env.h, path, env.redTok, env.redCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("self reset = %d: %s", rec.Code, rec.Body.String())
	}

	// The reload is a state change: it must leave an actor in the audit trail.
	var (
		actorID *int64
		detail  []byte
	)
	if err := env.pool.QueryRow(ctx,
		`SELECT actor_user_id, detail FROM audit_logs WHERE action='gamebox.reset_requested'`).
		Scan(&actorID, &detail); err != nil {
		t.Fatalf("self reset audit row: %v", err)
	}
	if actorID == nil || *actorID != redUserID {
		t.Fatalf("audit actor = %v, want %d", actorID, redUserID)
	}
	var detailMap map[string]any
	if err := json.Unmarshal(detail, &detailMap); err != nil {
		t.Fatalf("audit detail = %s: %v", detail, err)
	}
	if detailMap["self"] != true || detailMap["gamebox_id"] != float64(gameboxID) {
		t.Fatalf("audit detail = %s", detail)
	}

	rec = postJSONCSRF(t, env.h, path, env.redTok, env.redCSRF, nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("self reset cooldown = %d, want 429", rec.Code)
	}

	// 不能重置别队的实例。
	rec = postJSONCSRF(t, env.h, path, env.blueTok, env.blueCSRF, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-team reset = %d, want 404", rec.Code)
	}
}
