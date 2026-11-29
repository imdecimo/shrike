package round

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/decimo/shrike/internal/store/db"
)

var ErrRoundActive = errors.New("round: 仍有进行中的回合")

func PauseTx(ctx context.Context, tx pgx.Tx, eventID int64) error {
	q := db.New(tx)
	roundRow, err := q.GetRunningRoundForUpdate(ctx, eventID)
	if errors.Is(err, pgx.ErrNoRows) {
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
		return nil
	}
	if err != nil {
		return err
	}
	if err := q.EndRoundNow(ctx, roundRow.ID); err != nil {
		return err
	}
	if _, err := q.CancelPendingJobsForEventKind(ctx, db.CancelPendingJobsForEventKindParams{
		Kind: JobKindRoundSettle, EventID: eventID,
	}); err != nil {
		return err
	}
	if _, err := q.CancelPendingJobsForEventKind(ctx, db.CancelPendingJobsForEventKindParams{
		Kind: JobKindRoundStart, EventID: eventID,
	}); err != nil {
		return err
	}
	_, err = EnqueueSettle(ctx, q, eventID, roundRow.ID, time.Now().UTC())
	return err
}
