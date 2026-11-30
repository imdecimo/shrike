// Package submission validates player flag submissions against the current
// round's rotated flags and records the ones that count for scoring.
package submission

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/store/db"
)

var (
	ErrInvalidFormat = errors.New("flag 格式不正确")
	ErrNotFound      = errors.New("flag 不存在")
	ErrSelf          = errors.New("不能提交本队 Flag")
	ErrDuplicate     = errors.New("本回合已提交过该 Flag")
	ErrClosed        = errors.New("当前不在提交窗口")
)

type Service struct {
	q       *db.Queries
	keyring *flag.Keyring
}

func NewService(q *db.Queries, keyring *flag.Keyring) *Service {
	return &Service{q: q, keyring: keyring}
}

type Result struct {
	Accepted     bool  `json:"accepted"`
	Points       int   `json:"points"`
	RoundSeq     int32 `json:"round_seq"`
	SubmissionID int64 `json:"submission_id"`
	// RoundID and VictimGameboxID are internal: they scope the anti-cheat rules
	// and must not widen the player-facing response.
	RoundID         int64 `json:"-"`
	VictimGameboxID int64 `json:"-"`
}

// Submit validates raw against the running round and stores the submission
// with the submitter's IP; the anti-cheat rules later read that IP back. Only
// accepted submissions are written: invalid, self and duplicate attempts are
// answered without touching flag_submissions.
func (s *Service) Submit(ctx context.Context, ev db.Event, teamID int64, raw, ip string) (Result, error) {
	if ev.Status != string(event.StatusRunning) {
		return Result{}, ErrClosed
	}
	normalized := flag.Normalize(raw)
	if !flag.Match(normalized, ev.FlagFormat) {
		return Result{}, ErrInvalidFormat
	}
	roundRow, err := s.q.GetRunningRound(ctx, ev.ID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Result{}, ErrClosed
		}
		return Result{}, err
	}
	if roundRow.EndedAt.Valid && time.Now().After(roundRow.EndedAt.Time) {
		return Result{}, ErrClosed
	}
	hash := flag.Hash(normalized)
	gb, err := s.q.GetGameboxByFlagHash(ctx, db.GetGameboxByFlagHashParams{
		EventID: ev.ID, CurrentFlagHash: hash, CurrentFlagRound: pgtype.Int8{Int64: int64(roundRow.Seq), Valid: true},
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Result{}, ErrNotFound
		}
		return Result{}, err
	}
	if gb.TeamID == teamID {
		return Result{}, ErrSelf
	}
	tg, err := s.q.GetTarget(ctx, gb.TargetID)
	if err != nil {
		return Result{}, err
	}
	points := 0
	rules, err := event.ParseRules(ev.Rules)
	if err == nil && rules.AttackMode == "fixed" {
		points = int(tg.AttackPoints)
	}
	sub, err := s.q.InsertFlagSubmission(ctx, db.InsertFlagSubmissionParams{
		EventID: ev.ID, RoundID: roundRow.ID, SubmitterTeamID: teamID,
		VictimGameboxID: gb.ID, FlagHash: hash, Points: int32(points), Ip: ip,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return Result{}, ErrDuplicate
		}
		return Result{}, err
	}
	return Result{Accepted: true, Points: points, RoundSeq: roundRow.Seq, RoundID: roundRow.ID, SubmissionID: sub.ID, VictimGameboxID: gb.ID}, nil
}
