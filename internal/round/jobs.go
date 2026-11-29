package round

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

const (
	JobKindRoundStart   = "round.start"
	JobKindRoundSettle  = "round.settle"
	JobKindCheckerCheck = "checker.check"
)

type StartPayload struct {
	EventID int64 `json:"event_id"`
	Seq     int32 `json:"seq"`
}

type SettlePayload struct {
	EventID int64 `json:"event_id"`
	RoundID int64 `json:"round_id"`
}

type CheckPayload struct {
	EventID   int64 `json:"event_id"`
	RoundID   int64 `json:"round_id"`
	GameboxID int64 `json:"gamebox_id"`
}

func EnqueueStart(ctx context.Context, q *db.Queries, eventID int64, seq int32, runAt time.Time) (db.Job, error) {
	payload, err := json.Marshal(StartPayload{EventID: eventID, Seq: seq})
	if err != nil {
		return db.Job{}, err
	}
	return q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind: JobKindRoundStart, Payload: payload,
		RunAt: pgtype.Timestamptz{Time: runAt.UTC(), Valid: true}, MaxAttempts: 5,
	})
}

func EnqueueSettle(ctx context.Context, q *db.Queries, eventID, roundID int64, runAt time.Time) (db.Job, error) {
	payload, err := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundID})
	if err != nil {
		return db.Job{}, err
	}
	return q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind: JobKindRoundSettle, Payload: payload,
		RunAt: pgtype.Timestamptz{Time: runAt.UTC(), Valid: true}, MaxAttempts: 5,
	})
}

func EnqueueCheck(ctx context.Context, q *db.Queries, eventID, roundID, gameboxID int64) (db.Job, error) {
	payload, err := json.Marshal(CheckPayload{EventID: eventID, RoundID: roundID, GameboxID: gameboxID})
	if err != nil {
		return db.Job{}, err
	}
	return q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind: JobKindCheckerCheck, Payload: payload,
		RunAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}, MaxAttempts: 3,
	})
}
