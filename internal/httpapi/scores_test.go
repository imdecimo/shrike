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

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/round"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

type scoresEnv struct {
	pool        *pgxpool.Pool
	h           http.Handler
	adminToken  string
	adminCSRF   string
	memberToken string
	otherToken  string
	otherCSRF   string
	eventID     int64
	roundID     int64
	teamID      int64
}

func newScoresEnv(t *testing.T) scoresEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	fake := gamebox.NewFake()
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: fake, Ports: gamebox.PortPool{Start: 19500, End: 19510},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	keyring, err := flag.NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	engine := round.New(round.Config{
		Pool: pool, Gameboxes: svc, Keyring: keyring,
		CheckerDir: t.TempDir(), PublicHost: "127.0.0.1",
	})
	h := New(Deps{
		Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q,
		Gameboxes: svc, Rounds: engine, Flags: keyring,
	})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,round_duration_seconds,public_scoreboard)
		 VALUES ('scores','tok','finished',300,true) RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	var teamID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-scores','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	var roundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at) VALUES ($1,1,'settled',now(),now()) RETURNING id`,
		eventID).Scan(&roundID); err != nil {
		t.Fatalf("insert round: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO score_snapshots (round_id,team_id,attack_points,defense_points,adjustment_points,round_total,cumulative_total,rank,last_score_at)
		 VALUES ($1,$2,10,20,0,30,30,1,now())`, roundID, teamID); err != nil {
		t.Fatalf("insert snapshot: %v", err)
	}
	adminToken, adminCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	memberToken, _, memberID := newTestUserSession(t, pool, q, "blue", "user")
	otherToken, otherCSRF, _ := newTestUserSession(t, pool, q, "outsider", "user")
	if _, err := pool.Exec(ctx,
		`INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,'captain')`,
		teamID, memberID, eventID); err != nil {
		t.Fatalf("insert member: %v", err)
	}
	return scoresEnv{
		pool: pool, h: h, adminToken: adminToken, adminCSRF: adminCSRF,
		memberToken: memberToken, otherToken: otherToken, otherCSRF: otherCSRF,
		eventID: eventID, roundID: roundID, teamID: teamID,
	}
}

func (e scoresEnv) get(path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func auditCount(t *testing.T, e scoresEnv, action string) int {
	t.Helper()
	var count int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE event_id=$1 AND action=$2 AND actor_user_id IS NOT NULL`,
		e.eventID, action).Scan(&count); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	return count
}

func TestScoreboardVisibility(t *testing.T) {
	e := newScoresEnv(t)
	path := "/api/events/" + strconv.FormatInt(e.eventID, 10) + "/scoreboard"

	rec := e.get(path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("public scoreboard = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		EventID int64 `json:"event_id"`
		Scores  []struct {
			Rank     int32  `json:"rank"`
			TeamID   int64  `json:"team_id"`
			TeamName string `json:"team_name"`
			Total    int32  `json:"cumulative_total"`
		} `json:"scores"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode scoreboard: %v", err)
	}
	if body.EventID != e.eventID || len(body.Scores) != 1 {
		t.Fatalf("scoreboard = %s", rec.Body.String())
	}
	if s := body.Scores[0]; s.Rank != 1 || s.TeamID != e.teamID || s.TeamName != "Blue" || s.Total != 30 {
		t.Fatalf("score row = %+v", s)
	}

	// Hiding the scoreboard restricts it to staff and members of this event.
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE events SET public_scoreboard=false WHERE id=$1`, e.eventID); err != nil {
		t.Fatalf("hide scoreboard: %v", err)
	}
	for _, tc := range []struct {
		name  string
		token string
		want  int
	}{
		{"anonymous", "", http.StatusForbidden},
		{"other", e.otherToken, http.StatusForbidden},
		{"member", e.memberToken, http.StatusOK},
		{"admin", e.adminToken, http.StatusOK},
	} {
		if rec := e.get(path, tc.token); rec.Code != tc.want {
			t.Fatalf("%s scoreboard = %d body = %s", tc.name, rec.Code, rec.Body.String())
		}
	}
}

func TestScoreHistory(t *testing.T) {
	e := newScoresEnv(t)
	path := "/api/events/" + strconv.FormatInt(e.eventID, 10) + "/scores/history"

	if rec := e.get(path, ""); rec.Code != http.StatusOK {
		t.Fatalf("public history = %d body = %s", rec.Code, rec.Body.String())
	}
	rec := e.get(path, e.adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("history = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		History []struct {
			RoundSeq   int32 `json:"round_seq"`
			Rank       int32 `json:"rank"`
			TeamID     int64 `json:"team_id"`
			Cumulative int32 `json:"cumulative_total"`
		} `json:"history"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode history: %v", err)
	}
	if len(body.History) != 1 || body.History[0].RoundSeq != 1 || body.History[0].Cumulative != 30 {
		t.Fatalf("history = %s", rec.Body.String())
	}

	if _, err := e.pool.Exec(context.Background(),
		`UPDATE events SET public_scoreboard=false WHERE id=$1`, e.eventID); err != nil {
		t.Fatalf("hide scoreboard: %v", err)
	}
	if rec := e.get(path, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("anonymous hidden history = %d", rec.Code)
	}
}

func TestScoreAdjustmentOnSettledRoundNeedsRecompute(t *testing.T) {
	e := newScoresEnv(t)
	rec := postJSONCSRF(t, e.h, "/api/admin/score-adjustments", e.adminToken, e.adminCSRF, map[string]any{
		"event_id": e.eventID, "team_id": e.teamID, "round_id": e.roundID, "points": 5, "reason": "bonus",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("adjustment = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Adjustment struct {
			Points int32  `json:"points"`
			Reason string `json:"reason"`
		} `json:"adjustment"`
		RecomputeRequired bool `json:"recompute_required"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode adjustment: %v", err)
	}
	if !body.RecomputeRequired || body.Adjustment.Points != 5 || body.Adjustment.Reason != "bonus" {
		t.Fatalf("adjustment = %s", rec.Body.String())
	}

	var scheduledID int64
	if err := e.pool.QueryRow(context.Background(),
		`INSERT INTO rounds (event_id,seq,status) VALUES ($1,2,'scheduled') RETURNING id`, e.eventID).Scan(&scheduledID); err != nil {
		t.Fatalf("insert scheduled round: %v", err)
	}
	rec = postJSONCSRF(t, e.h, "/api/admin/score-adjustments", e.adminToken, e.adminCSRF, map[string]any{
		"event_id": e.eventID, "team_id": e.teamID, "round_id": scheduledID, "points": -3, "reason": "penalty",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("scheduled adjustment = %d body = %s", rec.Code, rec.Body.String())
	}
	body.RecomputeRequired = true
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode scheduled adjustment: %v", err)
	}
	if body.RecomputeRequired {
		t.Fatalf("scheduled round adjustment should not require recompute: %s", rec.Body.String())
	}
	if count := auditCount(t, e, "score.adjusted"); count != 2 {
		t.Fatalf("score.adjusted audit rows = %d, want 2", count)
	}

	rec = postJSONCSRF(t, e.h, "/api/admin/score-adjustments", e.otherToken, e.otherCSRF, map[string]any{
		"event_id": e.eventID, "team_id": e.teamID, "round_id": e.roundID, "points": 5, "reason": "bonus",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider adjustment = %d", rec.Code)
	}
	rec = postJSONCSRF(t, e.h, "/api/admin/score-adjustments", e.adminToken, e.adminCSRF, map[string]any{
		"event_id": e.eventID, "team_id": e.teamID, "round_id": e.roundID, "points": 0, "reason": "none",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("zero-point adjustment = %d", rec.Code)
	}
	rec = postJSONCSRF(t, e.h, "/api/admin/score-adjustments", e.adminToken, e.adminCSRF, map[string]any{
		"event_id": e.eventID, "team_id": e.teamID, "round_id": e.roundID, "points": 5, "reason": "   ",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("blank-reason adjustment = %d", rec.Code)
	}
}

func TestRecomputeEndpoint(t *testing.T) {
	e := newScoresEnv(t)
	path := "/api/admin/events/" + strconv.FormatInt(e.eventID, 10) + "/rounds/1/recompute"

	// An adjustment on a settled round only takes effect once recomputed.
	if rec := postJSONCSRF(t, e.h, "/api/admin/score-adjustments", e.adminToken, e.adminCSRF, map[string]any{
		"event_id": e.eventID, "team_id": e.teamID, "round_id": e.roundID, "points": 5, "reason": "bonus",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("adjustment = %d body = %s", rec.Code, rec.Body.String())
	}

	rec := postJSONCSRF(t, e.h, path, e.adminToken, e.adminCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("recompute = %d body = %s", rec.Code, rec.Body.String())
	}
	var report struct {
		Rounds int `json:"rounds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil || report.Rounds != 1 {
		t.Fatalf("recompute response = %s, %v", rec.Body.String(), err)
	}
	var cumulative int32
	if err := e.pool.QueryRow(context.Background(),
		`SELECT cumulative_total FROM score_snapshots WHERE round_id=$1 AND team_id=$2`,
		e.roundID, e.teamID).Scan(&cumulative); err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if cumulative != 5 {
		t.Fatalf("recomputed cumulative = %d, want 5", cumulative)
	}
	if count := auditCount(t, e, "round.recomputed"); count != 1 {
		t.Fatalf("round.recomputed audit rows = %d, want 1", count)
	}
	rec = e.get("/api/events/"+strconv.FormatInt(e.eventID, 10)+"/scoreboard", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("scoreboard after recompute = %d body = %s", rec.Code, rec.Body.String())
	}
	var board struct {
		Scores []struct {
			Adjustment int32 `json:"adjustment_points"`
			Cumulative int32 `json:"cumulative_total"`
		} `json:"scores"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &board); err != nil {
		t.Fatalf("decode scoreboard: %v", err)
	}
	if len(board.Scores) != 1 || board.Scores[0].Adjustment != 5 || board.Scores[0].Cumulative != 5 {
		t.Fatalf("scoreboard after recompute = %s", rec.Body.String())
	}

	if _, err := e.pool.Exec(context.Background(),
		`UPDATE events SET status='running' WHERE id=$1`, e.eventID); err != nil {
		t.Fatalf("restart event: %v", err)
	}
	rec = postJSONCSRF(t, e.h, path, e.adminToken, e.adminCSRF, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("running recompute = %d body = %s", rec.Code, rec.Body.String())
	}

	rec = postJSONCSRF(t, e.h, path, e.otherToken, e.otherCSRF, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider recompute = %d", rec.Code)
	}

	// A seq with no settled round at or after it is a client error, not 500.
	rec = postJSONCSRF(t, e.h,
		"/api/admin/events/"+strconv.FormatInt(e.eventID, 10)+"/rounds/5/recompute",
		e.adminToken, e.adminCSRF, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("recompute past last round = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestRecomputeOnPausedEvent(t *testing.T) {
	e := newScoresEnv(t)
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE events SET status='paused' WHERE id=$1`, e.eventID); err != nil {
		t.Fatalf("pause event: %v", err)
	}
	path := "/api/admin/events/" + strconv.FormatInt(e.eventID, 10) + "/rounds/1/recompute"
	rec := postJSONCSRF(t, e.h, path, e.adminToken, e.adminCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("paused recompute = %d body = %s", rec.Code, rec.Body.String())
	}
	if count := auditCount(t, e, "round.recomputed"); count != 1 {
		t.Fatalf("round.recomputed audit rows = %d, want 1", count)
	}
	if count := auditCount(t, e, "round.recomputed_partial"); count != 0 {
		t.Fatalf("round.recomputed_partial audit rows = %d, want 0", count)
	}
}

func TestAdminRounds(t *testing.T) {
	e := newScoresEnv(t)
	path := "/api/admin/events/" + strconv.FormatInt(e.eventID, 10) + "/rounds"

	if rec := e.get(path, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous rounds = %d", rec.Code)
	}
	if rec := e.get(path, e.otherToken); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider rounds = %d", rec.Code)
	}
	rec := e.get(path, e.adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("rounds = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Rounds []struct {
			ID      int64   `json:"id"`
			Seq     int32   `json:"seq"`
			Status  string  `json:"status"`
			EndedAt *string `json:"ended_at"`
		} `json:"rounds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode rounds: %v", err)
	}
	if len(body.Rounds) != 1 || body.Rounds[0].ID != e.roundID || body.Rounds[0].Status != "settled" {
		t.Fatalf("rounds = %s", rec.Body.String())
	}
	if body.Rounds[0].EndedAt == nil {
		t.Fatalf("settled round missing ended_at: %s", rec.Body.String())
	}

	if rec := e.get("/api/admin/events/99999/rounds", e.adminToken); rec.Code != http.StatusNotFound {
		t.Fatalf("missing event rounds = %d", rec.Code)
	}
}
