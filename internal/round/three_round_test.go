package round

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

// TestThreeRoundSimulation drives the full M3 loop at engine level: two teams,
// three rounds of start → check → submit → settle. It avoids HTTP and the real
// round timer (each round's ended_at is pulled into the past) so the whole match
// runs in milliseconds. Task 7 covers the submission matrix over HTTP and Task 9
// covers the event lifecycle transitions.
func TestThreeRoundSimulation(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	checkerDir := env.engine.checkerDir
	if err := os.WriteFile(filepath.Join(checkerDir, "check.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
	var blueID, redID int64
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Red','inv-red','approved') RETURNING id`,
		eventID).Scan(&redID); err != nil {
		t.Fatalf("insert red team: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `SELECT id FROM teams WHERE event_id=$1 AND name='Blue'`, eventID).Scan(&blueID); err != nil {
		t.Fatalf("load blue team: %v", err)
	}
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	var previousBlueHash []byte
	for seq := int32(1); seq <= 3; seq++ {
		roundRow, err := env.q.CreateRound(ctx, db.CreateRoundParams{
			EventID: eventID, Seq: seq,
			PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		})
		if err != nil {
			t.Fatalf("CreateRound %d: %v", seq, err)
		}
		startPayload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: seq})
		if err := env.engine.HandleStartJob(ctx, startPayload); err != nil {
			t.Fatalf("Start round %d: %v", seq, err)
		}
		details, err := env.engine.gameboxes.DetailsForEvent(ctx, eventID)
		if err != nil {
			t.Fatalf("details: %v", err)
		}
		if len(details) != 2 {
			t.Fatalf("round %d details = %d, want 2", seq, len(details))
		}
		var blueGamebox, redGamebox int64
		var blueHash []byte
		for _, detail := range details {
			checkPayload, _ := json.Marshal(CheckPayload{EventID: eventID, RoundID: roundRow.ID, GameboxID: detail.Gamebox.ID})
			if err := env.engine.HandleCheckJob(ctx, checkPayload); err != nil {
				t.Fatalf("check %d: %v", detail.Gamebox.ID, err)
			}
			if detail.Team.ID == blueID {
				blueGamebox = detail.Gamebox.ID
				blueHash = detail.Gamebox.CurrentFlagHash
			}
			if detail.Team.ID == redID {
				redGamebox = detail.Gamebox.ID
			}
		}
		if blueGamebox == 0 || redGamebox == 0 || len(blueHash) == 0 {
			t.Fatalf("missing gamebox/flag for round %d", seq)
		}
		if previousBlueHash != nil && bytes.Equal(previousBlueHash, blueHash) {
			t.Fatalf("round %d reused the previous round's flag hash", seq)
		}
		previousBlueHash = append([]byte(nil), blueHash...)
		if _, err := env.q.InsertFlagSubmission(ctx, db.InsertFlagSubmissionParams{
			EventID: eventID, RoundID: roundRow.ID, SubmitterTeamID: redID,
			VictimGameboxID: blueGamebox, FlagHash: blueHash, Points: 50,
		}); err != nil {
			t.Fatalf("insert submission: %v", err)
		}
		if _, err := env.pool.Exec(ctx,
			`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
			t.Fatalf("end round: %v", err)
		}
		settlePayload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
		if err := env.engine.HandleSettleJob(ctx, settlePayload); err != nil {
			t.Fatalf("Settle round %d: %v", seq, err)
		}
		var roundSnapshots int
		if err := env.pool.QueryRow(ctx,
			`SELECT count(*) FROM score_snapshots WHERE round_id=$1`, roundRow.ID).Scan(&roundSnapshots); err != nil {
			t.Fatalf("count round %d snapshots: %v", seq, err)
		}
		if roundSnapshots != 2 {
			t.Fatalf("round %d snapshots = %d, want 2", seq, roundSnapshots)
		}
		if seq == 2 {
			var blueAfterTwo, redAfterTwo int
			if err := env.pool.QueryRow(ctx,
				`SELECT cumulative_total FROM score_snapshots WHERE round_id=$1 AND team_id=$2`,
				roundRow.ID, blueID).Scan(&blueAfterTwo); err != nil {
				t.Fatalf("load blue cumulative after round 2: %v", err)
			}
			if err := env.pool.QueryRow(ctx,
				`SELECT cumulative_total FROM score_snapshots WHERE round_id=$1 AND team_id=$2`,
				roundRow.ID, redID).Scan(&redAfterTwo); err != nil {
				t.Fatalf("load red cumulative after round 2: %v", err)
			}
			if blueAfterTwo != 60 || redAfterTwo != 160 {
				t.Fatalf("cumulative after round 2 = blue %d / red %d, want 60/160", blueAfterTwo, redAfterTwo)
			}
		}
	}

	var blueCumulative, redCumulative int
	if err := env.pool.QueryRow(ctx,
		`SELECT cumulative_total FROM score_snapshots s JOIN rounds r ON r.id=s.round_id WHERE r.event_id=$1 AND r.seq=3 AND s.team_id=$2`,
		eventID, blueID).Scan(&blueCumulative); err != nil {
		t.Fatalf("load blue cumulative: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`SELECT cumulative_total FROM score_snapshots s JOIN rounds r ON r.id=s.round_id WHERE r.event_id=$1 AND r.seq=3 AND s.team_id=$2`,
		eventID, redID).Scan(&redCumulative); err != nil {
		t.Fatalf("load red cumulative: %v", err)
	}
	if blueCumulative != 90 || redCumulative != 240 {
		t.Fatalf("cumulative = blue %d / red %d, want 90/240", blueCumulative, redCumulative)
	}
	var snapshots int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM score_snapshots s JOIN rounds r ON r.id=s.round_id WHERE r.event_id=$1`,
		eventID).Scan(&snapshots); err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	if snapshots != 6 {
		t.Fatalf("snapshots = %d, want 6", snapshots)
	}
}
