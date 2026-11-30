package round

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/anticheat"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

// volumeWorld is 11 teams x 4 targets with a submission distribution whose
// population mean+3σ separates the "extreme" team from the other ten.
type volumeWorld struct {
	pool    *pgxpool.Pool
	q       *db.Queries
	eventID int64
	roundID int64
	extreme int64
}

func seedVolumeWorld(t *testing.T, roundEnded bool) volumeWorld {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	var eventID, roundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('r','screen-r','running') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("event: %v", err)
	}
	endedAt := pgtype.Timestamptz{Time: time.Now().Add(5 * time.Minute), Valid: true}
	if roundEnded {
		endedAt = pgtype.Timestamptz{Time: time.Now().Add(-time.Second), Valid: true}
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'running',now(),$2) RETURNING id`, eventID, endedAt).Scan(&roundID); err != nil {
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
			if _, err := pool.Exec(ctx,
				`INSERT INTO check_results (round_id,gamebox_id,status,message,latency_ms,attempt)
				 VALUES ($1,$2,'ok','ok',10,1)`, roundID, boxID); err != nil {
				t.Fatalf("check result: %v", err)
			}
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
	return volumeWorld{pool: pool, q: q, eventID: eventID, roundID: roundID, extreme: extreme}
}

func (w volumeWorld) assertVolumeSpike(t *testing.T) {
	t.Helper()
	alerts, err := w.q.ListAntiCheatAlerts(context.Background(), db.ListAntiCheatAlertsParams{EventID: w.eventID, Limit: 10})
	if err != nil {
		t.Fatalf("alerts: %v", err)
	}
	wantSubject := fmt.Sprintf("volume:%d:%d", w.roundID, w.extreme)
	if len(alerts) != 1 || alerts[0].Rule != "volume_spike" || alerts[0].Subject != wantSubject {
		t.Fatalf("alerts = %+v, want subject %s", alerts, wantSubject)
	}
}

// TestEvaluateAlertsFlagsVolumeSpike is the rule's unit test: it calls
// evaluateAlerts directly and leaves the settle pipeline out of scope.
func TestEvaluateAlertsFlagsVolumeSpike(t *testing.T) {
	w := seedVolumeWorld(t, false)
	// counts: 10×1 + 30 → mean 3.64, σ 8.34, limit ≈ 28.65; only the extreme
	// team is above the limit.
	engine := New(Config{Pool: w.pool, Alerts: anticheat.New(w.q, slog.New(slog.NewTextHandler(io.Discard, nil)))})
	engine.evaluateAlerts(context.Background(), w.eventID, w.roundID)
	w.assertVolumeSpike(t)
}

// TestHandleSettleJobEmitsVolumeSpike covers the settlement call site, not just
// the rule: a round that settles through HandleSettleJob must leave the alert
// behind. The engine is built without a keyring or checker because settling an
// already-seeded round only needs the gamebox service and the alert service.
func TestHandleSettleJobEmitsVolumeSpike(t *testing.T) {
	w := seedVolumeWorld(t, true)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: w.pool, Runtime: gamebox.NewFake(),
		Ports: gamebox.PortPool{Start: 19400, End: 19420}, Concurrency: 2, Logger: logger,
	})
	engine := New(Config{
		Pool: w.pool, Logger: logger, Gameboxes: svc,
		SettleTimeout: 100 * time.Millisecond,
		Alerts:        anticheat.New(w.q, logger),
	})
	payload, err := json.Marshal(SettlePayload{EventID: w.eventID, RoundID: w.roundID})
	if err != nil {
		t.Fatalf("marshal settle payload: %v", err)
	}
	if err := engine.HandleSettleJob(context.Background(), payload); err != nil {
		t.Fatalf("HandleSettleJob: %v", err)
	}
	w.assertVolumeSpike(t)
}
