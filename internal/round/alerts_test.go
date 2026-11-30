package round

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/decimo/shrike/internal/anticheat"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func TestEvaluateAlertsFlagsVolumeSpike(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	var eventID, roundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('r','screen-r','running') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("event: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`, eventID).Scan(&roundID); err != nil {
		t.Fatalf("round: %v", err)
	}
	targets := make([]int64, 0, 4)
	for i := 0; i < 4; i++ {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,$2,'img',80) RETURNING id`,
			eventID, fmt.Sprintf("web%d", i)).Scan(&id); err != nil {
			t.Fatalf("target: %v", err)
		}
		targets = append(targets, id)
	}
	teams := make([]int64, 0, 11)
	for i := 0; i < 11; i++ {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,$2,$3,'approved') RETURNING id`,
			eventID, fmt.Sprintf("T%d", i), fmt.Sprintf("inv-t%d", i)).Scan(&id); err != nil {
			t.Fatalf("team: %v", err)
		}
		teams = append(teams, id)
	}
	// 11 teams × 4 targets = 44 boxes. The unique index forbids the same team
	// submitting the same victim box twice in one round, so the "volume" team
	// needs 30 distinct victim boxes.
	boxes := make([][]int64, len(teams))
	for i, teamID := range teams {
		boxes[i] = make([]int64, len(targets))
		for k, targetID := range targets {
			var boxID int64
			if err := pool.QueryRow(ctx,
				`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
				eventID, teamID, targetID).Scan(&boxID); err != nil {
				t.Fatalf("gamebox: %v", err)
			}
			boxes[i][k] = boxID
		}
	}
	extreme := teams[10]
	// 10 teams with 1 valid submission each.
	for i := 0; i < 10; i++ {
		if _, err := q.InsertFlagSubmission(ctx, db.InsertFlagSubmissionParams{
			EventID: eventID, RoundID: roundID, SubmitterTeamID: teams[i],
			VictimGameboxID: boxes[1][0], FlagHash: []byte{0, byte(i)}, Points: 1,
		}); err != nil {
			t.Fatalf("body submission: %v", err)
		}
	}
	// The extreme team submits to 30 distinct boxes it does not own.
	written := 0
	for i := 0; i < 10 && written < 30; i++ {
		for k := 0; k < len(targets) && written < 30; k++ {
			if _, err := q.InsertFlagSubmission(ctx, db.InsertFlagSubmissionParams{
				EventID: eventID, RoundID: roundID, SubmitterTeamID: extreme,
				VictimGameboxID: boxes[i][k], FlagHash: []byte{1, byte(written)}, Points: 1,
			}); err != nil {
				t.Fatalf("extreme submission: %v", err)
			}
			written++
		}
	}
	// counts: 10×1 + 30 → mean 3.64, σ 8.34, limit ≈ 28.65; only the extreme
	// team is above the limit.
	engine := New(Config{Pool: pool, Alerts: anticheat.New(q, slog.New(slog.NewTextHandler(io.Discard, nil)))})
	engine.evaluateAlerts(ctx, eventID, roundID)
	alerts, err := q.ListAntiCheatAlerts(ctx, db.ListAntiCheatAlertsParams{EventID: eventID, Limit: 10})
	if err != nil {
		t.Fatalf("alerts: %v", err)
	}
	wantSubject := fmt.Sprintf("volume:%d:%d", roundID, extreme)
	if len(alerts) != 1 || alerts[0].Rule != "volume_spike" || alerts[0].Subject != wantSubject {
		t.Fatalf("alerts = %+v, want subject %s", alerts, wantSubject)
	}
}
