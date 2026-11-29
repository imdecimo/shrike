package round

import (
	"context"
	"errors"

	"github.com/decimo/shrike/internal/event"
)

// ErrRecomputeState rejects recompute while rounds are still moving; only a
// paused or finished event has a stable set of settled rounds to recompute.
var ErrRecomputeState = errors.New("round: 仅暂停或结束的赛事可重算")

// ErrNothingToRecompute marks a recompute request whose seq has no settled
// round at or after it.
var ErrNothingToRecompute = errors.New("round: 没有可重算的已结算回合")

// RecomputeReport summarises one recompute cascade.
type RecomputeReport struct {
	Rounds int `json:"rounds"`
}

// RecomputeFrom recomputes every settled round at or after seq and rewrites
// their snapshots. Rounds are processed in sequence order, so each round's
// cumulative total is derived from the freshly recomputed predecessor.
func (e *Engine) RecomputeFrom(ctx context.Context, eventID, seq int64) (RecomputeReport, error) {
	var report RecomputeReport
	if eventID <= 0 || seq <= 0 {
		return report, errors.New("round: 缺少 event_id/seq")
	}
	unlock, err := e.gameboxes.AcquireEventLock(ctx, eventID)
	if err != nil {
		return report, err
	}
	defer unlock()

	ev, err := e.q.GetEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	if ev.Status != string(event.StatusPaused) && ev.Status != string(event.StatusFinished) {
		return report, ErrRecomputeState
	}
	rounds, err := e.q.ListRoundsByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	for _, roundRow := range rounds {
		if int64(roundRow.Seq) < seq || roundRow.Status != "settled" {
			continue
		}
		result, err := e.computeRound(ctx, ev, roundRow)
		if err != nil {
			return report, err
		}
		if err := e.persistSnapshots(ctx, roundRow, result); err != nil {
			return report, err
		}
		report.Rounds++
	}
	if report.Rounds == 0 {
		return report, ErrNothingToRecompute
	}
	return report, nil
}
