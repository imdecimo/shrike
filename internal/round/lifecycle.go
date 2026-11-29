package round

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

var (
	ErrRoundActive   = errors.New("round: 仍有进行中的回合")
	ErrRoundSettling = errors.New("round: 当前回合正在结算")
)

func PauseTx(ctx context.Context, tx pgx.Tx, eventID int64) error {
	q := db.New(tx)
	if _, err := q.GetSettlingRound(ctx, eventID); err == nil {
		return ErrRoundSettling
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	roundRow, err := q.GetRunningRoundForUpdate(ctx, eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		// A settle job can flip the round to settling between the check above and
		// this lock; refuse the pause rather than leave the event paused with no
		// live round to resume.
		if _, settlingErr := q.GetSettlingRound(ctx, eventID); settlingErr == nil {
			return ErrRoundSettling
		} else if !errors.Is(settlingErr, pgx.ErrNoRows) {
			return settlingErr
		}
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := q.PauseRound(ctx, roundRow.ID); err != nil {
		return err
	}
	_, err = q.CancelPendingJobsForEventKind(ctx, db.CancelPendingJobsForEventKindParams{
		Kind: JobKindRoundSettle, EventID: eventID,
	})
	return err
}

func ResumeTx(ctx context.Context, tx pgx.Tx, eventID int64) error {
	q := db.New(tx)
	roundRow, err := q.GetPausedRoundForUpdate(ctx, eventID)
	if err == nil {
		resumed, err := q.ResumeRound(ctx, roundRow.ID)
		if err != nil {
			return err
		}
		runAt := resumed.EndedAt.Time
		_, err = EnqueueSettle(ctx, q, eventID, roundRow.ID, runAt)
		return err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// No paused round: either pause landed while no round was live, or the
	// round/start job was never armed. Re-arm what the start job would have
	// done instead of leaving a running event without a round.
	if _, err := q.GetRunningRoundForUpdate(ctx, eventID); err == nil {
		return nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if _, err := q.GetSettlingRound(ctx, eventID); err == nil {
		return nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	latest, err := q.GetLatestRound(ctx, eventID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return armStart(ctx, q, eventID, 1)
	case err != nil:
		return err
	case latest.Status == "scheduled":
		return enqueueStartUnlessPending(ctx, q, eventID, latest.Seq)
	case latest.Status == "settled":
		return armStart(ctx, q, eventID, latest.Seq+1)
	default:
		return nil
	}
}

// armStart creates (or reuses) the scheduled round for seq and enqueues its
// round.start job once.
func armStart(ctx context.Context, q *db.Queries, eventID int64, seq int32) error {
	created, err := q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: seq,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		return err
	}
	if created.Status != "scheduled" {
		return nil
	}
	return enqueueStartUnlessPending(ctx, q, eventID, created.Seq)
}

func enqueueStartUnlessPending(ctx context.Context, q *db.Queries, eventID int64, seq int32) error {
	pending, err := q.CountPendingStartJobs(ctx, db.CountPendingStartJobsParams{
		EventID: eventID, Seq: seq,
	})
	if err != nil {
		return err
	}
	if pending > 0 {
		return nil
	}
	_, err = EnqueueStart(ctx, q, eventID, seq, time.Now().UTC())
	return err
}

func FinishTx(ctx context.Context, tx pgx.Tx, eventID int64) error {
	q := db.New(tx)
	roundRow, err := q.GetRunningRoundForUpdate(ctx, eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		// No live round to close, but stale start/settle jobs must not outlive the
		// finished event.
		if err := cancelPendingRoundJobs(ctx, q, eventID); err != nil {
			return err
		}
		return nil
	}
	if err != nil {
		return err
	}
	if err := q.EndRoundNow(ctx, roundRow.ID); err != nil {
		return err
	}
	if err := cancelPendingRoundJobs(ctx, q, eventID); err != nil {
		return err
	}
	_, err = EnqueueSettle(ctx, q, eventID, roundRow.ID, time.Now().UTC())
	return err
}

func cancelPendingRoundJobs(ctx context.Context, q *db.Queries, eventID int64) error {
	for _, kind := range []string{JobKindRoundSettle, JobKindRoundStart} {
		if _, err := q.CancelPendingJobsForEventKind(ctx, db.CancelPendingJobsForEventKindParams{
			Kind: kind, EventID: eventID,
		}); err != nil {
			return err
		}
	}
	return nil
}
