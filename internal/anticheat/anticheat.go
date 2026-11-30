// Package anticheat evaluates the spec's alert-only anti-cheat rules. It never
// blocks a submission and never stores flag material.
package anticheat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

type Service struct {
	q   *db.Queries
	log *slog.Logger
}

func New(q *db.Queries, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{q: q, log: logger}
}

type alertDetail struct {
	Teams int `json:"teams"`
}

func (s *Service) insert(ctx context.Context, eventID int64, rule, subject string, detail any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	rows, err := s.q.InsertAntiCheatAlert(ctx, db.InsertAntiCheatAlertParams{
		EventID: eventID, Rule: rule, Severity: "warning", Subject: subject, Detail: raw,
	})
	if err != nil {
		return err
	}
	if rows > 0 {
		s.log.Warn("anti-cheat alert", "event_id", eventID, "rule", rule, "subject", subject)
	}
	return nil
}

// EvaluateSubmission checks the two submission-time rules:
//   - the same victim gamebox's flag was captured by >=3 distinct teams in the
//     same round within 10s;
//   - the submitting IP has been used by >=2 distinct teams in 30m.
func (s *Service) EvaluateSubmission(ctx context.Context, eventID, roundID int64, roundSeq int32, victimGameboxID int64, ip string) error {
	now := time.Now()
	count, err := s.q.CountDistinctSubmittersForGameboxSince(ctx, db.CountDistinctSubmittersForGameboxSinceParams{
		EventID: eventID, RoundID: roundID, VictimGameboxID: victimGameboxID,
		CreatedAt: pgtypeTime(now.Add(-10 * time.Second)),
	})
	if err != nil {
		return err
	}
	var errs []error
	if count >= 3 {
		subject := fmt.Sprintf("flag:%d:%d", roundSeq, victimGameboxID)
		if err := s.insert(ctx, eventID, "shared_flag", subject, alertDetail{Teams: int(count)}); err != nil {
			errs = append(errs, err)
		}
	}
	if ip == "" {
		return errors.Join(errs...)
	}
	teams, err := s.q.CountDistinctTeamsByIPSince(ctx, db.CountDistinctTeamsByIPSinceParams{
		EventID: eventID, Ip: ip, CreatedAt: pgtypeTime(now.Add(-30 * time.Minute)),
	})
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	if teams >= 2 {
		if err := s.insert(ctx, eventID, "ip_cluster",
			"ip:"+ip, map[string]any{"teams": teams, "ip": ip}); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// threshold returns mean, population stddev and mean+3σ for the counts. Fewer
// than three teams cannot establish a population, so the limit is 0.
func threshold(counts []int) (mean, sd, limit float64) {
	if len(counts) < 3 {
		return 0, 0, 0
	}
	for _, n := range counts {
		mean += float64(n)
	}
	mean /= float64(len(counts))
	for _, n := range counts {
		sd += (float64(n) - mean) * (float64(n) - mean)
	}
	sd = math.Sqrt(sd / float64(len(counts)))
	return mean, sd, mean + 3*sd
}

// EvaluateRound flags teams whose valid submission count in the round exceeds
// mean+3σ. It is called once per settle, after persistence.
func (s *Service) EvaluateRound(ctx context.Context, eventID, roundID int64) error {
	rows, err := s.q.ListTeamSubmissionCountsForRound(ctx, roundID)
	if err != nil {
		return err
	}
	counts := make([]int, 0, len(rows))
	for _, row := range rows {
		counts = append(counts, int(row.Submissions))
	}
	_, _, limit := threshold(counts)
	if limit <= 0 {
		return nil
	}
	for _, row := range rows {
		if float64(row.Submissions) <= limit {
			continue
		}
		subject := fmt.Sprintf("volume:%d:%d", roundID, row.SubmitterTeamID)
		if err := s.insert(ctx, eventID, "volume_spike", subject, map[string]any{
			"submissions": row.Submissions,
			"limit":       limit,
		}); err != nil {
			return err
		}
	}
	return nil
}

func pgtypeTime(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: true}
}
