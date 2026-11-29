package round

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/decimo/shrike/internal/realtime"
)

// loadTeamsAndGameboxes returns name -> id maps for the event's teams and boxes.
func loadTeamsAndGameboxes(t *testing.T, env startEnv, eventID int64) (map[string]int64, map[string]int64) {
	t.Helper()
	rows, err := env.pool.Query(context.Background(),
		`SELECT t.name, t.id, g.id FROM gameboxes g JOIN teams t ON t.id=g.team_id
		 WHERE g.event_id=$1`, eventID)
	if err != nil {
		t.Fatalf("load gameboxes: %v", err)
	}
	defer rows.Close()
	teamID := map[string]int64{}
	gameboxID := map[string]int64{}
	for rows.Next() {
		var name string
		var team, box int64
		if err := rows.Scan(&name, &team, &box); err != nil {
			t.Fatalf("scan gamebox: %v", err)
		}
		teamID[name] = team
		gameboxID[name] = box
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("load gameboxes: %v", err)
	}
	return teamID, gameboxID
}

func subscribeTopic(t *testing.T, hub *realtime.Hub, eventID int64, topic string) *realtime.Subscriber {
	t.Helper()
	sub, _, _, err := hub.Subscribe(context.Background(), eventID, []string{topic}, 0)
	if err != nil {
		t.Fatalf("subscribe %s: %v", topic, err)
	}
	t.Cleanup(sub.Close)
	return sub
}

func nextFrame(t *testing.T, sub *realtime.Subscriber, topic string) realtime.Event {
	t.Helper()
	select {
	case ev := <-sub.Events():
		if ev.Topic != topic {
			t.Fatalf("frame topic = %q, want %q", ev.Topic, topic)
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatalf("no %s frame published", topic)
	}
	return realtime.Event{}
}

// The latest snapshots query orders by team_id, so the published frame must be
// re-sorted: the big screen renders payload order verbatim.
func TestHandleSettleJobPublishesRankOrderedScoreboard(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	for _, name := range []string{"Red", "Green"} {
		if _, err := env.pool.Exec(ctx,
			`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,$2,$3,'approved')`,
			eventID, name, "inv-rank-"+name); err != nil {
			t.Fatalf("insert team %s: %v", name, err)
		}
	}
	roundRow, _, _ := seedRunningRound(t, env, eventID)
	teamID, gameboxID := loadTeamsAndGameboxes(t, env, eventID)
	if len(teamID) != 3 {
		t.Fatalf("teams = %+v, want 3", teamID)
	}
	for _, box := range gameboxID {
		if _, err := env.pool.Exec(ctx,
			`INSERT INTO check_results (round_id,gamebox_id,status) VALUES ($1,$2,'ok')`,
			roundRow.ID, box); err != nil {
			t.Fatalf("insert check: %v", err)
		}
	}
	// Red 100, Green 50, Blue 0: ranks 1/2/3 while team_id order is Blue,Red,Green.
	for i, item := range []struct {
		submitter string
		victim    string
	}{
		{"Red", "Blue"},
		{"Red", "Green"},
		{"Green", "Blue"},
	} {
		if _, err := env.pool.Exec(ctx,
			`INSERT INTO flag_submissions
			   (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid,created_at)
			 VALUES ($1,$2,$3,$4,$5,true,$6)`,
			eventID, roundRow.ID, teamID[item.submitter], gameboxID[item.victim],
			[]byte{byte(i + 1)}, time.Date(2026, 11, 29, 10, 0, i, 0, time.UTC)); err != nil {
			t.Fatalf("insert submission: %v", err)
		}
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("end round: %v", err)
	}

	hub := realtime.New(64, 8)
	env.engine.pub = realtime.NewPublisher(hub)
	sub := subscribeTopic(t, hub, eventID, "scoreboard")

	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("HandleSettleJob: %v", err)
	}

	frame := nextFrame(t, sub, "scoreboard")
	board, ok := frame.Data.(realtime.Scoreboard)
	if !ok {
		t.Fatalf("frame data type = %T", frame.Data)
	}
	if board.RoundSeq != roundRow.Seq {
		t.Fatalf("round_seq = %d, want %d", board.RoundSeq, roundRow.Seq)
	}
	if len(board.Scores) != 3 {
		t.Fatalf("scores = %+v, want 3 rows", board.Scores)
	}
	wantTeams := []int64{teamID["Red"], teamID["Green"], teamID["Blue"]}
	for i, row := range board.Scores {
		if row.Rank != int32(i+1) {
			t.Fatalf("score[%d] rank = %d, want %d (%+v)", i, row.Rank, i+1, board.Scores)
		}
		if row.TeamID != wantTeams[i] {
			t.Fatalf("score[%d] team = %d, want %d (order must follow rank)",
				i, row.TeamID, wantTeams[i])
		}
	}
}

// Split mode stores points=0 at submit time and writes the real split share
// during settle; the feed must be re-published or it stays at "+0".
func TestHandleSettleJobRepublishesSettledSubmissionPoints(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx,
		`UPDATE events SET rules='{"attack_mode":"split"}'::jsonb WHERE id=$1`, eventID); err != nil {
		t.Fatalf("set split rules: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE targets SET attack_points=101 WHERE event_id=$1`, eventID); err != nil {
		t.Fatalf("set attack points: %v", err)
	}
	for _, name := range []string{"Red", "Green"} {
		if _, err := env.pool.Exec(ctx,
			`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,$2,$3,'approved')`,
			eventID, name, "inv-split-"+name); err != nil {
			t.Fatalf("insert team %s: %v", name, err)
		}
	}
	roundRow, _, _ := seedRunningRound(t, env, eventID)
	teamID, gameboxID := loadTeamsAndGameboxes(t, env, eventID)
	if len(teamID) != 3 {
		t.Fatalf("teams = %+v, want 3", teamID)
	}
	for _, box := range gameboxID {
		if _, err := env.pool.Exec(ctx,
			`INSERT INTO check_results (round_id,gamebox_id,status) VALUES ($1,$2,'ok')`,
			roundRow.ID, box); err != nil {
			t.Fatalf("insert check: %v", err)
		}
	}
	// Blue and Red both capture Green's box: 101 splits 51/50 by submission time.
	for i, submitter := range []string{"Blue", "Red"} {
		if _, err := env.pool.Exec(ctx,
			`INSERT INTO flag_submissions
			   (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid,created_at)
			 VALUES ($1,$2,$3,$4,$5,true,$6)`,
			eventID, roundRow.ID, teamID[submitter], gameboxID["Green"],
			[]byte{byte(i + 1)}, time.Date(2026, 11, 29, 10, 0, i, 0, time.UTC)); err != nil {
			t.Fatalf("insert submission: %v", err)
		}
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("end round: %v", err)
	}

	hub := realtime.New(64, 8)
	env.engine.pub = realtime.NewPublisher(hub)
	sub := subscribeTopic(t, hub, eventID, "submissions")

	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("HandleSettleJob: %v", err)
	}

	frame := nextFrame(t, sub, "submissions")
	feed, ok := frame.Data.(realtime.Submissions)
	if !ok {
		t.Fatalf("frame data type = %T", frame.Data)
	}
	if len(feed.Submissions) != 2 {
		t.Fatalf("submissions = %+v, want 2 rows", feed.Submissions)
	}
	points := map[int64]int32{}
	for _, row := range feed.Submissions {
		points[row.SubmitterTeamID] = row.Points
		if row.RoundSeq != roundRow.Seq {
			t.Fatalf("row round_seq = %d, want %d", row.RoundSeq, roundRow.Seq)
		}
	}
	if points[teamID["Blue"]] != 51 || points[teamID["Red"]] != 50 {
		t.Fatalf("published points = %+v, want blue 51 / red 50", points)
	}
}

// A round with no valid submissions must not publish an empty feed frame.
func TestHandleSettleJobSkipsEmptySubmissionFeed(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	roundRow, gameboxID, _ := seedRunningRound(t, env, eventID)
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status) VALUES ($1,$2,'ok')`,
		roundRow.ID, gameboxID); err != nil {
		t.Fatalf("insert check: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("end round: %v", err)
	}
	hub := realtime.New(64, 8)
	env.engine.pub = realtime.NewPublisher(hub)
	sub := subscribeTopic(t, hub, eventID, "submissions")

	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("HandleSettleJob: %v", err)
	}
	select {
	case ev := <-sub.Events():
		t.Fatalf("unexpected %s frame for a round without submissions: %+v", ev.Topic, ev.Data)
	case <-time.After(100 * time.Millisecond):
	}
}
