package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

type overviewEnv struct {
	pool         *pgxpool.Pool
	h            http.Handler
	adminToken   string
	refereeToken string
	memberToken  string
	eventID      int64
	roundID      int64
	blueBoxID    int64
	redBoxID     int64
	greenBoxID   int64
}

func newOverviewEnv(t *testing.T) overviewEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('overview','tok','running') RETURNING id`,
	).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	team := func(name string) int64 {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,$2,$3,'approved') RETURNING id`,
			eventID, name, "inv-"+name).Scan(&id); err != nil {
			t.Fatalf("insert team %s: %v", name, err)
		}
		return id
	}
	blue, red, green := team("Blue"), team("Red"), team("Green")
	var targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,'web','img',80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	box := func(teamID int64, status string) int64 {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,$4) RETURNING id`,
			eventID, teamID, targetID, status).Scan(&id); err != nil {
			t.Fatalf("insert gamebox: %v", err)
		}
		return id
	}
	blueBox := box(blue, "running")
	redBox := box(red, "running")
	greenBox := box(green, "error")
	var roundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`, eventID).Scan(&roundID); err != nil {
		t.Fatalf("insert round: %v", err)
	}
	// One box is checked twice (down, then ok); the overview must report the
	// latest state per gamebox, not one entry per checker attempt.
	for _, item := range []struct {
		box    int64
		status string
		at     string
	}{
		{blueBox, "down", "now()-interval '1 minute'"},
		{blueBox, "ok", "now()"},
		{redBox, "ok", "now()"},
		{greenBox, "down", "now()"},
	} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO check_results (round_id,gamebox_id,status,checked_at) VALUES ($1,$2,$3,`+item.at+`)`,
			roundID, item.box, item.status); err != nil {
			t.Fatalf("insert check: %v", err)
		}
	}
	// Three valid submissions, one of them within the last minute.
	for _, item := range []struct {
		submitter, box int64
		at             string
	}{
		{blue, redBox, "now()-interval '10 minutes'"},
		{green, redBox, "now()-interval '2 minutes'"},
		{red, blueBox, "now()"},
	} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO flag_submissions (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid,created_at)
			 VALUES ($1,$2,$3,$4,'\x0102'::bytea,true,`+item.at+`)`,
			eventID, roundID, item.submitter, item.box); err != nil {
			t.Fatalf("insert submission: %v", err)
		}
	}

	adminToken, _, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	refereeToken, _, refereeID := newTestUserSession(t, pool, q, "ref", "user")
	memberToken, _, memberID := newTestUserSession(t, pool, q, "blue", "user")
	if _, err := pool.Exec(ctx,
		`INSERT INTO event_staff (event_id,user_id,role) VALUES ($1,$2,'referee')`,
		eventID, refereeID); err != nil {
		t.Fatalf("insert referee: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO team_members (team_id,user_id,event_id,role) VALUES ($1,$2,$3,'captain')`,
		blue, memberID, eventID); err != nil {
		t.Fatalf("insert member: %v", err)
	}
	return overviewEnv{
		pool: pool, h: h, adminToken: adminToken, refereeToken: refereeToken, memberToken: memberToken,
		eventID: eventID, roundID: roundID,
		blueBoxID: blueBox, redBoxID: redBox, greenBoxID: greenBox,
	}
}

func (e overviewEnv) get(token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet,
		"/api/admin/events/"+strconv.FormatInt(e.eventID, 10)+"/overview", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestOverviewCounts(t *testing.T) {
	e := newOverviewEnv(t)
	rec := e.get(e.adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("overview = %d body = %s", rec.Code, rec.Body.String())
	}

	var body struct {
		Overview overviewView `json:"overview"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Overview.EventID != e.eventID || body.Overview.EventStatus != "running" {
		t.Fatalf("overview event = %+v", body.Overview)
	}
	if body.Overview.Round == nil || body.Overview.Round.ID != e.roundID || body.Overview.Round.Status != "running" {
		t.Fatalf("overview round = %+v", body.Overview.Round)
	}
	if body.Overview.Gameboxes.Running != 2 || body.Overview.Gameboxes.Error != 1 {
		t.Fatalf("gameboxes = %+v", body.Overview.Gameboxes)
	}
	if body.Overview.Gameboxes.Total != 3 {
		t.Fatalf("gameboxes total = %+v", body.Overview.Gameboxes)
	}
	if body.Overview.Checks.OK != 2 || body.Overview.Checks.Down != 1 {
		t.Fatalf("checks = %+v", body.Overview.Checks)
	}
	if body.Overview.Checks.Total != 3 {
		t.Fatalf("checks total = %+v", body.Overview.Checks)
	}
	if body.Overview.Submissions.Total != 3 || body.Overview.Submissions.LastMinute != 1 {
		t.Fatalf("submissions = %+v", body.Overview.Submissions)
	}
	if strings.Contains(strings.ToLower(rec.Body.String()), "flag") {
		t.Fatalf("overview leaked flag field: %s", rec.Body.String())
	}
}

func TestOverviewAccess(t *testing.T) {
	e := newOverviewEnv(t)
	if rec := e.get(e.refereeToken); rec.Code != http.StatusOK {
		t.Fatalf("referee overview = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := e.get(e.memberToken); rec.Code != http.StatusForbidden {
		t.Fatalf("team member overview = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestOverviewRoundEmptyWhenSettled(t *testing.T) {
	e := newOverviewEnv(t)
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE rounds SET status='settled' WHERE id=$1`, e.roundID); err != nil {
		t.Fatalf("settle round: %v", err)
	}
	rec := e.get(e.adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("overview = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Overview overviewView `json:"overview"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Overview.Round != nil {
		t.Fatalf("round = %+v, want null when no round is running", body.Overview.Round)
	}
	if body.Overview.Checks.Total != 0 {
		t.Fatalf("checks = %+v, want zero without a running round", body.Overview.Checks)
	}
}
