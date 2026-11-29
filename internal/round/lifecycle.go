package round

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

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
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	resumed, err := q.ResumeRound(ctx, roundRow.ID)
	if err != nil {
		return err
	}
	runAt := resumed.EndedAt.Time
	_, err = EnqueueSettle(ctx, q, eventID, roundRow.ID, runAt)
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
