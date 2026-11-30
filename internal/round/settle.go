package round

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/scoring"
	"github.com/decimo/shrike/internal/store/db"
)

func (e *Engine) HandleSettleJob(ctx context.Context, payload json.RawMessage) error {
	var p SettlePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.EventID <= 0 || p.RoundID <= 0 {
		return errors.New("round.settle: 缺少 event_id/round_id")
	}
	unlock, err := e.gameboxes.AcquireEventLock(ctx, p.EventID)
	if err != nil {
		return err
	}
	defer unlock()

	ev, err := e.q.GetEvent(ctx, p.EventID)
	if err != nil {
		return err
	}
	roundRow, err := e.q.GetRound(ctx, p.RoundID)
	if err != nil {
		return err
	}
	if roundRow.Status == "settled" {
		return e.scheduleNextRound(ctx, roundRow)
	}
	if roundRow.Status == "aborted" {
		return nil
	}
	if roundRow.EndedAt.Valid && time.Now().Before(roundRow.EndedAt.Time) {
		timer := time.NewTimer(time.Until(roundRow.EndedAt.Time))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	settling, err := e.q.SetRoundSettling(ctx, roundRow.ID)
	if err != nil {
		return err
	}
	if settling == 0 {
		return nil
	}
	if err := e.waitForChecks(ctx, ev, roundRow); err != nil {
		return err
	}
	result, err := e.computeRound(ctx, ev, roundRow)
	if err != nil {
		return err
	}
	if err := e.persistSnapshots(ctx, roundRow, result); err != nil {
		return err
	}
	e.evaluateAlerts(ctx, p.EventID, roundRow.ID)
	e.publishRound(ctx, p.EventID)
	e.publishScoreboard(ctx, ev, roundRow)
	e.publishSettledSubmissions(ctx, roundRow)
	if err := e.scheduleNextRound(ctx, roundRow); err != nil {
		return err
	}
	e.audit(ctx, p.EventID, roundRow.ID, "round.settled", map[string]any{
		"seq": roundRow.Seq, "teams": len(result.Teams),
	})
	return nil
}

func (e *Engine) evaluateAlerts(ctx context.Context, eventID, roundID int64) {
	if e.alerts == nil {
		return
	}
	if err := e.alerts.EvaluateRound(ctx, eventID, roundID); err != nil {
		e.log.Warn("anti-cheat round evaluation failed", "event_id", eventID, "round_id", roundID, "error", err)
	}
}

// scheduleNextRound marks the round settled and chains its successor in one
// transaction, so a retry cannot leave a settled round without a next round.
// It is also the reconcile path for an already settled round. Settling is not
// gated on the event status; only creating the successor is.
func (e *Engine) scheduleNextRound(ctx context.Context, roundRow db.Round) error {
	return e.inTx(ctx, func(tx pgx.Tx) error {
		q := db.New(tx)
		// Lock order matches pause/finish: event row first, then the round row.
		// Taking them in the opposite order here lets a concurrent pause hold
		// the event and wait for the round we are updating, so a deadlock retry
		// could see SetRoundSettling affect 0 rows and strand the round.
		status, err := q.GetEventStatusForShare(ctx, roundRow.EventID)
		if err != nil {
			return err
		}
		if roundRow.Status != "settled" {
			settled, err := q.SetRoundSettled(ctx, roundRow.ID)
			if err != nil {
				return err
			}
			if settled == 0 {
				return nil
			}
		}
		if status != string(event.StatusRunning) {
			return nil
		}
		next, err := q.CreateRound(ctx, db.CreateRoundParams{
			EventID: roundRow.EventID, Seq: roundRow.Seq + 1,
			PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		})
		if err != nil {
			return err
		}
		if next.Status != "scheduled" {
			return nil
		}
		return enqueueStartUnlessPending(ctx, q, roundRow.EventID, next.Seq)
	})
}

func (e *Engine) publishScoreboard(ctx context.Context, ev db.Event, roundRow db.Round) {
	if e.pub == nil {
		return
	}
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		rules = event.DefaultRules()
	}
	rows, err := e.q.ListLatestSnapshots(ctx, ev.ID)
	if err != nil {
		return
	}
	out := realtime.Scoreboard{RoundSeq: roundRow.Seq, Mode: rules.AttackMode, Scores: []realtime.ScoreRow{}}
	for _, row := range rows {
		out.Scores = append(out.Scores, realtime.ScoreRow{
			TeamID: row.TeamID, TeamName: row.TeamName,
			Attack: row.AttackPoints, Total: row.CumulativeTotal, Rank: row.Rank,
		})
	}
	// ListLatestSnapshots orders by team_id; the big screen renders payload
	// order verbatim, so the frame must be ordered by rank.
	sort.Slice(out.Scores, func(i, j int) bool {
		if out.Scores[i].Rank != out.Scores[j].Rank {
			return out.Scores[i].Rank < out.Scores[j].Rank
		}
		return out.Scores[i].TeamID < out.Scores[j].TeamID
	})
	e.pub.Publish(ev.ID, "scoreboard", out)
}

// publishSettledSubmissions re-broadcasts the round's submissions after settle
// wrote their real points: the accepted-submission frame carried the split-mode
// placeholder of 0, and the feed would otherwise stay at "+0" until reconnect.
func (e *Engine) publishSettledSubmissions(ctx context.Context, roundRow db.Round) {
	if e.pub == nil {
		return
	}
	rows, err := e.q.ListSubmissionViewsByRound(ctx, roundRow.ID)
	if err != nil || len(rows) == 0 {
		return
	}
	out := realtime.Submissions{Submissions: make([]realtime.Submission, 0, len(rows))}
	for _, row := range rows {
		out.Submissions = append(out.Submissions, realtime.Submission{
			ID: row.ID, RoundSeq: row.RoundSeq,
			SubmitterTeamID: row.SubmitterTeamID, SubmitterTeamName: row.SubmitterTeamName,
			VictimTeamName: row.VictimTeamName, TargetName: row.TargetName,
			Points: row.Points, CreatedAt: row.CreatedAt.Time,
		})
	}
	e.pub.Publish(roundRow.EventID, "submissions", out)
}

func (e *Engine) waitForChecks(ctx context.Context, ev db.Event, roundRow db.Round) error {
	details, err := e.gameboxes.DetailsForEvent(ctx, roundRow.EventID)
	if err != nil {
		return err
	}
	running := make(map[int64]bool, len(details))
	for _, detail := range details {
		if detail.Gamebox.Status == "running" {
			running[detail.Gamebox.ID] = true
		}
	}
	deadline := time.Now().Add(e.settleTimeout)
	for {
		latest, err := e.q.ListLatestCheckResults(ctx, roundRow.ID)
		if err != nil {
			return err
		}
		seen := make(map[int64]bool, len(latest))
		for _, row := range latest {
			seen[row.GameboxID] = true
		}
		missing := 0
		for gameboxID := range running {
			if !seen[gameboxID] {
				missing++
			}
		}
		if missing == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			for _, detail := range details {
				if !running[detail.Gamebox.ID] || seen[detail.Gamebox.ID] {
					continue
				}
				if _, err := e.q.InsertCheckResult(ctx, db.InsertCheckResultParams{
					RoundID: roundRow.ID, GameboxID: detail.Gamebox.ID,
					Status: "error", Message: "检查超时", LatencyMs: 0, Attempt: 1,
				}); err != nil {
					return err
				}
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (e *Engine) computeRound(ctx context.Context, ev db.Event, roundRow db.Round) (scoring.Result, error) {
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		rules = event.DefaultRules()
	}
	details, err := e.gameboxes.DetailsForEvent(ctx, roundRow.EventID)
	if err != nil {
		return scoring.Result{}, err
	}
	teams, err := e.q.ListApprovedTeamsByEvent(ctx, roundRow.EventID)
	if err != nil {
		return scoring.Result{}, err
	}
	latest, err := e.q.ListLatestCheckResults(ctx, roundRow.ID)
	if err != nil {
		return scoring.Result{}, err
	}
	subs, err := e.q.ListValidSubmissionsByRound(ctx, roundRow.ID)
	if err != nil {
		return scoring.Result{}, err
	}
	adjustments, err := e.q.SumAdjustmentsByRound(ctx, roundRow.ID)
	if err != nil {
		return scoring.Result{}, err
	}
	previous := map[int64]int{}
	if roundRow.Seq > 1 {
		rows, err := e.q.ListSnapshotsByEventSeq(ctx, db.ListSnapshotsByEventSeqParams{
			EventID: roundRow.EventID, Seq: roundRow.Seq - 1,
		})
		if err != nil {
			return scoring.Result{}, err
		}
		for _, row := range rows {
			previous[row.TeamID] = int(row.CumulativeTotal)
		}
	}

	in := scoring.Input{
		Targets:       map[int64]scoring.Target{},
		Checks:        map[int64]scoring.Check{},
		Adjustments:   map[int64]int{},
		Previous:      previous,
		AttackMode:    rules.AttackMode,
		DefensePoints: rules.DefensePoints,
		DownPenalty:   rules.DownPenalty,
		RoundEndedAt:  roundRow.EndedAt.Time,
	}
	for _, team := range teams {
		in.Teams = append(in.Teams, scoring.Team{ID: team.ID, Name: team.Name, CreatedAt: team.CreatedAt.Time})
	}
	gameboxTarget := map[int64]int64{}
	for _, detail := range details {
		defense := rules.DefensePoints
		if detail.Target.DefensePoints.Valid {
			defense = int(detail.Target.DefensePoints.Int32)
		}
		in.Targets[detail.Target.ID] = scoring.Target{
			ID: detail.Target.ID, AttackPoints: int(detail.Target.AttackPoints),
			DefensePoints: defense, DefensePointsSet: detail.Target.DefensePoints.Valid,
		}
		in.Gameboxes = append(in.Gameboxes, scoring.Gamebox{
			ID: detail.Gamebox.ID, TeamID: detail.Gamebox.TeamID, TargetID: detail.Gamebox.TargetID,
		})
		gameboxTarget[detail.Gamebox.ID] = detail.Target.ID
	}
	for _, row := range latest {
		in.Checks[row.GameboxID] = scoring.Check{
			GameboxID: row.GameboxID, Status: row.Status, CheckedAt: row.CheckedAt.Time,
		}
	}
	for _, sub := range subs {
		in.Submissions = append(in.Submissions, scoring.Submission{
			ID: sub.ID, SubmitterTeamID: sub.SubmitterTeamID,
			VictimGameboxID: sub.VictimGameboxID, VictimTargetID: gameboxTarget[sub.VictimGameboxID],
			SubmittedAt: sub.CreatedAt.Time,
		})
	}
	for _, row := range adjustments {
		in.Adjustments[row.TeamID] = int(row.Points)
	}
	return scoring.Settle(in), nil
}

func (e *Engine) persistSnapshots(ctx context.Context, roundRow db.Round, result scoring.Result) error {
	return e.inTx(ctx, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.DeleteScoreSnapshotsForRound(ctx, roundRow.ID); err != nil {
			return err
		}
		for _, team := range result.Teams {
			if err := q.InsertScoreSnapshot(ctx, db.InsertScoreSnapshotParams{
				RoundID: roundRow.ID, TeamID: team.TeamID,
				AttackPoints: int32(team.Attack), DefensePoints: int32(team.Defense),
				AdjustmentPoints: int32(team.Adjustment), RoundTotal: int32(team.RoundTotal),
				CumulativeTotal: int32(team.Cumulative), Rank: int32(team.Rank),
				LastScoreAt: pgtype.Timestamptz{Time: team.LastScoreAt, Valid: true},
			}); err != nil {
				return err
			}
		}
		for submissionID, points := range result.SubmissionPoints {
			if err := q.SetSubmissionPoints(ctx, db.SetSubmissionPointsParams{
				ID: submissionID, Points: int32(points),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *Engine) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
