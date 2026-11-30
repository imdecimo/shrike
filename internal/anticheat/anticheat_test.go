package anticheat

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

type env struct {
	q       *db.Queries
	svc     *Service
	eventID int64
	roundID int64
	boxID   int64
	teams   []int64
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('ac','screen-ac','running') RETURNING id`,
	).Scan(&eventID); err != nil {
		t.Fatalf("event: %v", err)
	}
	var roundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`, eventID).Scan(&roundID); err != nil {
		t.Fatalf("round: %v", err)
	}
	var targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,'web','img',80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("target: %v", err)
	}
	teams := make([]int64, 0, 3)
	for _, name := range []string{"Blue", "Red", "Green"} {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,$2,$3,'approved') RETURNING id`,
			eventID, name, "inv-"+name).Scan(&id); err != nil {
			t.Fatalf("team: %v", err)
		}
		teams = append(teams, id)
	}
	var boxID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
		eventID, teams[1], targetID).Scan(&boxID); err != nil {
		t.Fatalf("gamebox: %v", err)
	}
	return env{q: q, svc: New(q, slog.New(slog.NewTextHandler(io.Discard, nil))),
		eventID: eventID, roundID: roundID, boxID: boxID, teams: teams}
}

func (e env) submit(t *testing.T, teamID int64, ip string) {
	t.Helper()
	if _, err := e.q.InsertFlagSubmission(context.Background(), db.InsertFlagSubmissionParams{
		EventID: e.eventID, RoundID: e.roundID, SubmitterTeamID: teamID,
		VictimGameboxID: e.boxID, FlagHash: []byte{1, 2}, Points: 10, Ip: ip,
	}); err != nil {
		t.Fatalf("submission: %v", err)
	}
}

func alertCount(t *testing.T, e env, rule string) int {
	t.Helper()
	rows, err := e.q.ListAntiCheatAlerts(context.Background(), db.ListAntiCheatAlertsParams{EventID: e.eventID, Limit: 50})
	if err != nil {
		t.Fatalf("alerts: %v", err)
	}
	n := 0
	for _, row := range rows {
		if row.Rule == rule {
			n++
		}
	}
	return n
}

func TestSharedFlagAlertNeedsThreeTeams(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.submit(t, e.teams[0], "10.0.0.1")
	e.submit(t, e.teams[2], "10.0.0.2")
	if err := e.svc.EvaluateSubmission(ctx, e.eventID, e.boxID, 1, "10.0.0.3"); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if n := alertCount(t, e, "shared_flag"); n != 0 {
		t.Fatalf("2 teams should not alert, got %d", n)
	}
	e.submit(t, e.teams[1], "10.0.0.3")
	if err := e.svc.EvaluateSubmission(ctx, e.eventID, e.boxID, 1, "10.0.0.3"); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if n := alertCount(t, e, "shared_flag"); n != 1 {
		t.Fatalf("3 teams should alert once, got %d", n)
	}
	// 重复评估不产生第二行。
	_ = e.svc.EvaluateSubmission(ctx, e.eventID, e.boxID, 1, "10.0.0.3")
	if n := alertCount(t, e, "shared_flag"); n != 1 {
		t.Fatalf("dedupe failed, got %d", n)
	}
}

func TestIPClusterAlert(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.submit(t, e.teams[0], "203.0.113.9")
	e.submit(t, e.teams[1], "203.0.113.9")
	if err := e.svc.EvaluateSubmission(ctx, e.eventID, e.boxID, 1, "203.0.113.9"); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if n := alertCount(t, e, "ip_cluster"); n != 1 {
		t.Fatalf("ip cluster = %d", n)
	}
}

func TestThreshold(t *testing.T) {
	mean, sd, limit := threshold([]int{1, 1, 1, 10})
	if mean != 3.25 || sd <= 0 || limit <= 10 {
		t.Fatalf("mean=%v sd=%v limit=%v", mean, sd, limit)
	}
	if _, _, limit := threshold([]int{5}); limit != 0 {
		t.Fatalf("single team should not set a threshold: %v", limit)
	}
}
