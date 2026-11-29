package round

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/event"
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
	if ev.Status == string(event.StatusPaused) {
		return nil
	}
	roundRow, err := e.q.GetRound(ctx, p.RoundID)
	if err != nil {
		return err
	}
	if roundRow.Status == "settled" || roundRow.Status == "aborted" {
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
	if _, err := e.q.SetRoundSettling(ctx, roundRow.ID); err != nil {
		return err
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
	if _, err := e.q.SetRoundSettled(ctx, roundRow.ID); err != nil {
		return err
	}
	current, err := e.q.GetEvent(ctx, p.EventID)
	if err != nil {
		return err
	}
	if current.Status == string(event.StatusRunning) {
		next, err := e.q.CreateRound(ctx, db.CreateRoundParams{
			EventID: p.EventID, Seq: roundRow.Seq + 1,
			PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		})
		if err != nil {
			return err
		}
		if _, err := EnqueueStart(ctx, e.q, p.EventID, next.Seq, time.Now().UTC()); err != nil {
			return err
		}
	}
	e.audit(ctx, p.EventID, roundRow.ID, "round.settled", map[string]any{
		"seq": roundRow.Seq, "teams": len(result.Teams),
	})
	return nil
}

func (e *Engine) waitForChecks(ctx context.Context, ev db.Event, roundRow db.Round) error {
	details, err := e.gameboxes.DetailsForEvent(ctx, roundRow.EventID)
	if err != nil {
		return err
	}
	expected := len(details)
	deadline := time.Now().Add(e.settleTimeout)
	for {
		count, err := e.q.CountLatestCheckResults(ctx, roundRow.ID)
		if err != nil {
			return err
		}
		if int(count) >= expected {
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	latest, err := e.q.ListLatestCheckResults(ctx, roundRow.ID)
	if err != nil {
		return err
	}
	seen := make(map[int64]bool, len(latest))
	for _, row := range latest {
		seen[row.GameboxID] = true
	}
	for _, detail := range details {
		if seen[detail.Gamebox.ID] {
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
			ID: detail.Target.ID, AttackPoints: int(detail.Target.AttackPoints), DefensePoints: defense,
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
