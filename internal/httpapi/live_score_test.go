package httpapi

import (
	"context"
	"io"
	"log/slog"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

type liveEnv struct {
	h       *Handlers
	eventID int64
	blueID  int64
	greenID int64
	redBox  int64
}

func newLiveEnv(t *testing.T, rules string, attackPoints int32) liveEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := newHandlers(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,rules) VALUES ('live','tok','running',$1::jsonb) RETURNING id`,
		rules).Scan(&eventID); err != nil {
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
		`INSERT INTO targets (event_id,name,image,internal_port,attack_points)
		 VALUES ($1,'web','img',80,$2) RETURNING id`, eventID, attackPoints).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	box := func(teamID int64) int64 {
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
			eventID, teamID, targetID).Scan(&id); err != nil {
			t.Fatalf("insert gamebox: %v", err)
		}
		return id
	}
	box(blue)
	redBox := box(red)
	box(green)
	// 已结算回合，作为 live 的基数。
	var settledID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'settled',now()-interval '10 minutes',now()-interval '5 minutes') RETURNING id`,
		eventID).Scan(&settledID); err != nil {
		t.Fatalf("insert settled round: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO score_snapshots (round_id,team_id,attack_points,defense_points,adjustment_points,round_total,cumulative_total,rank)
		 VALUES ($1,$2,0,0,0,0,1000,1)`, settledID, blue); err != nil {
		t.Fatalf("insert snapshot: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,2,'running',now(),now()+interval '5 minutes')`, eventID); err != nil {
		t.Fatalf("insert running round: %v", err)
	}
	return liveEnv{h: h, eventID: eventID, blueID: blue, greenID: green, redBox: redBox}
}

func (e liveEnv) submit(t *testing.T, submitterID int64, at string) {
	t.Helper()
	if _, err := e.h.pool.Exec(context.Background(),
		`INSERT INTO flag_submissions (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid,points,created_at)
		 SELECT $1,id,$2,$3,'\x0102'::bytea,true,0,$4::timestamptz FROM rounds WHERE event_id=$1 AND status='running'`,
		e.eventID, submitterID, e.redBox, at); err != nil {
		t.Fatalf("insert submission: %v", err)
	}
}

func scoreOf(t *testing.T, snap any, teamID int64) (attack, total int32) {
	t.Helper()
	scores := snap.(realtime.Scoreboard).Scores
	for _, row := range scores {
		if row.TeamID == teamID {
			return row.Attack, row.Total
		}
	}
	t.Fatalf("team %d missing from %+v", teamID, scores)
	return 0, 0
}

// assertRanks checks the frame is ordered by total and ranked 1..n without gaps.
func assertRanks(t *testing.T, snap realtime.Scoreboard) {
	t.Helper()
	for i, row := range snap.Scores {
		if row.Rank != int32(i+1) {
			t.Fatalf("rank[%d] = %d, want %d (%+v)", i, row.Rank, i+1, snap.Scores)
		}
		if i > 0 && snap.Scores[i-1].Total < row.Total {
			t.Fatalf("scores not ordered by total: %+v", snap.Scores)
		}
	}
}

func TestLiveScoreSplitSharedAndRemainder(t *testing.T) {
	env := newLiveEnv(t, `{"attack_mode":"split"}`, 101)
	env.submit(t, env.blueID, "2026-11-29T10:00:00Z")
	env.submit(t, env.greenID, "2026-11-29T10:00:01Z")

	snap, err := env.h.scoreboardSnapshot(context.Background(), env.eventID)
	if err != nil {
		t.Fatalf("scoreboardSnapshot: %v", err)
	}
	if snap.Mode != "split" || snap.RoundSeq != 2 {
		t.Fatalf("snapshot meta = %+v", snap)
	}
	blueAttack, blueTotal := scoreOf(t, snap, env.blueID)
	greenAttack, _ := scoreOf(t, snap, env.greenID)
	// 101 分、2 支队伍：最早的 Blue 51，Green 50。
	if blueAttack != 51 || greenAttack != 50 {
		t.Fatalf("split attack = blue %d green %d", blueAttack, greenAttack)
	}
	if blueTotal != 1051 {
		t.Fatalf("blue live total = %d, want 1000+51", blueTotal)
	}
	assertRanks(t, snap)
}

// A team's later submissions on the same victim gamebox add nothing. The DB's
// flag_submissions_valid_unique index makes that case unreachable through real
// submissions, so it is pinned here on the pure algorithm instead.
func TestAddSplitAttackIgnoresRepeatSubmissions(t *testing.T) {
	at := func(sec int) pgtype.Timestamptz {
		return pgtype.Timestamptz{Time: time.Date(2026, 11, 29, 10, 0, sec, 0, time.UTC), Valid: true}
	}
	rows := []db.ListValidSubmissionsWithTargetRow{
		{ID: 1, SubmitterTeamID: 10, VictimGameboxID: 100, AttackPoints: 101, CreatedAt: at(0)},
		{ID: 2, SubmitterTeamID: 20, VictimGameboxID: 100, AttackPoints: 101, CreatedAt: at(1)},
		{ID: 3, SubmitterTeamID: 10, VictimGameboxID: 100, AttackPoints: 101, CreatedAt: at(2)},
	}
	out := map[int64]int32{}
	addSplitAttack(rows, out)
	if out[10] != 51 || out[20] != 50 || len(out) != 2 {
		t.Fatalf("split points = %+v, want blue 51 green 50", out)
	}
}

func TestLiveScoreFixedCountsEachSubmission(t *testing.T) {
	env := newLiveEnv(t, `{"attack_mode":"fixed"}`, 100)
	env.submit(t, env.blueID, "2026-11-29T10:00:00Z")
	env.submit(t, env.greenID, "2026-11-29T10:00:01Z")
	snap, err := env.h.scoreboardSnapshot(context.Background(), env.eventID)
	if err != nil {
		t.Fatalf("scoreboardSnapshot: %v", err)
	}
	if attack, _ := scoreOf(t, snap, env.blueID); attack != 100 {
		t.Fatalf("blue fixed attack = %d", attack)
	}
	if len(snap.History) == 0 || snap.History[0].Total != 1000 {
		t.Fatalf("history = %+v", snap.History)
	}
	if snap.Mode != "fixed" || snap.RoundSeq != 2 {
		t.Fatalf("snapshot meta = %+v", snap)
	}
	assertRanks(t, snap)
}

func TestLiveScoreHistoryCappedToLatestRounds(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := newHandlers(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,rules) VALUES ('cap','tok','running','{"attack_mode":"fixed"}') RETURNING id`,
	).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	var teamID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-cap','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	for seq := 1; seq <= 35; seq++ {
		var roundID int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
			 VALUES ($1,$2,'settled',now()-interval '10 minutes',now()-interval '5 minutes') RETURNING id`,
			eventID, seq).Scan(&roundID); err != nil {
			t.Fatalf("insert settled round %d: %v", seq, err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO score_snapshots (round_id,team_id,cumulative_total,rank) VALUES ($1,$2,$3,1)`,
			roundID, teamID, 100*seq); err != nil {
			t.Fatalf("insert snapshot %d: %v", seq, err)
		}
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,36,'running',now(),now()+interval '5 minutes')`, eventID); err != nil {
		t.Fatalf("insert running round: %v", err)
	}

	snap, err := h.scoreboardSnapshot(ctx, eventID)
	if err != nil {
		t.Fatalf("scoreboardSnapshot: %v", err)
	}
	if len(snap.History) != 30 {
		t.Fatalf("history points = %d, want 30", len(snap.History))
	}
	if snap.History[0].RoundSeq != 6 || snap.History[len(snap.History)-1].RoundSeq != 35 {
		t.Fatalf("history range = %d..%d, want 6..35",
			snap.History[0].RoundSeq, snap.History[len(snap.History)-1].RoundSeq)
	}
}

func TestPublishLiveScoreboardOmitsHistory(t *testing.T) {
	env := newLiveEnv(t, `{"attack_mode":"fixed"}`, 100)
	ctx := context.Background()
	hub := realtime.New(8, 4)
	env.h.hub = hub
	sub, _, _, err := hub.Subscribe(ctx, env.eventID, []string{"scoreboard"}, 0)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Close()

	env.h.publishLiveScoreboard(ctx, env.eventID)

	select {
	case ev := <-sub.Events():
		board, ok := ev.Data.(realtime.Scoreboard)
		if !ok {
			t.Fatalf("frame data type = %T", ev.Data)
		}
		if board.RoundSeq == 0 {
			t.Fatalf("round_seq = 0, want the running round")
		}
		if len(board.History) != 0 {
			t.Fatalf("history = %+v, want none on a live frame", board.History)
		}
		if len(board.Scores) == 0 {
			t.Fatalf("scores empty")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no scoreboard frame published")
	}
}

// Between accept and publish the round can flip to settling; the snapshot then
// has no running round and must not reach clients as a round_seq 0 point.
func TestPublishLiveScoreboardSkipsWithoutRunningRound(t *testing.T) {
	env := newLiveEnv(t, `{"attack_mode":"fixed"}`, 100)
	ctx := context.Background()
	if _, err := env.h.pool.Exec(ctx,
		`UPDATE rounds SET status='settled' WHERE event_id=$1 AND status='running'`, env.eventID); err != nil {
		t.Fatalf("settle running round: %v", err)
	}
	hub := realtime.New(8, 4)
	env.h.hub = hub
	sub, _, _, err := hub.Subscribe(ctx, env.eventID, []string{"scoreboard"}, 0)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Close()

	env.h.publishLiveScoreboard(ctx, env.eventID)

	select {
	case ev := <-sub.Events():
		t.Fatalf("unexpected scoreboard frame: %+v", ev.Data)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestGameboxesSnapshotIncludesCurrentRoundChecks(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: gamebox.NewFake(), Ports: gamebox.PortPool{Start: 19600, End: 19610},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	h := newHandlers(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q, Gameboxes: svc})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('boxes','tok','running') RETURNING id`,
	).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	var targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,'web','img',80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	var boxIDs []int64
	for i, name := range []string{"Blue", "Red"} {
		var teamID int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,$2,$3,'approved') RETURNING id`,
			eventID, name, "inv-box-"+strconv.Itoa(i)).Scan(&teamID); err != nil {
			t.Fatalf("insert team: %v", err)
		}
		var boxID int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
			eventID, teamID, targetID).Scan(&boxID); err != nil {
			t.Fatalf("insert gamebox: %v", err)
		}
		boxIDs = append(boxIDs, boxID)
	}
	var roundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at)
		 VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`, eventID).Scan(&roundID); err != nil {
		t.Fatalf("insert round: %v", err)
	}
	// The first box checked in twice; the snapshot must carry only the latest state.
	for _, item := range []struct {
		box    int64
		status string
		at     string
	}{
		{boxIDs[0], "down", "now()-interval '1 minute'"},
		{boxIDs[0], "ok", "now()"},
		{boxIDs[1], "mumble", "now()"},
	} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO check_results (round_id,gamebox_id,status,checked_at) VALUES ($1,$2,$3,`+item.at+`)`,
			roundID, item.box, item.status); err != nil {
			t.Fatalf("insert check: %v", err)
		}
	}

	snap, err := h.gameboxesSnapshot(ctx, eventID)
	if err != nil {
		t.Fatalf("gameboxesSnapshot: %v", err)
	}
	if len(snap.Gameboxes) != 2 {
		t.Fatalf("gameboxes = %+v", snap.Gameboxes)
	}
	if len(snap.Checks) != 2 {
		t.Fatalf("checks = %+v", snap.Checks)
	}
	got := map[int64]string{}
	for _, check := range snap.Checks {
		got[check.GameboxID] = check.Status
	}
	if got[boxIDs[0]] != "ok" || got[boxIDs[1]] != "mumble" {
		t.Fatalf("check states = %+v", got)
	}
}
