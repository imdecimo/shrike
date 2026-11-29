package round

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/decimo/shrike/internal/checker"
	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/store/db"
)

func (e *Engine) HandleCheckJob(ctx context.Context, payload json.RawMessage) error {
	var p CheckPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.EventID <= 0 || p.RoundID <= 0 || p.GameboxID <= 0 {
		return errors.New("checker.check: 缺少 event_id/round_id/gamebox_id")
	}
	roundRow, err := e.q.GetRound(ctx, p.RoundID)
	if err != nil {
		return err
	}
	if roundRow.Status != "running" && roundRow.Status != "settling" {
		return nil
	}
	detail, err := e.gameboxes.Detail(ctx, p.GameboxID)
	if err != nil {
		return err
	}
	if detail.Gamebox.CurrentFlagRound.Valid && detail.Gamebox.CurrentFlagRound.Int64 != int64(roundRow.Seq) {
		return nil
	}
	ev, err := e.q.GetEvent(ctx, p.EventID)
	if err != nil {
		return err
	}
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		rules = event.DefaultRules()
	}

	flagPlain := ""
	if len(detail.Gamebox.CurrentFlagCiphertext) > 0 {
		gen := e.keyring.Generator(ev.FlagFormat)
		decrypted, err := gen.Decrypt(detail.Gamebox.CurrentFlagCiphertext)
		if err != nil {
			return e.recordCheck(ctx, p, checker.Result{Status: checker.StatusError, Message: "Flag 解密失败"}, 1)
		}
		flagPlain = decrypted
	}

	chk, err := checker.ForTarget(detail.Target, e.checkerDir)
	if err != nil {
		return e.recordCheck(ctx, p, checker.Result{Status: checker.StatusError, Message: err.Error()}, 1)
	}

	attempts := rules.CheckerRetries + 1
	grace := time.Duration(rules.CheckerGraceSeconds) * time.Second
	if grace <= 0 {
		grace = time.Second
	}
	interval := grace / time.Duration(attempts)
	if interval < 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	var last checker.Result
	for attempt := 1; attempt <= attempts; attempt++ {
		// Hold a limiter slot only while the checker actually runs. Sleeping
		// between attempts must not consume check capacity.
		release, err := e.limiter.Acquire(ctx, detail.Target.ID)
		if err != nil {
			return err
		}
		last = chk.Check(ctx, checker.Input{
			Host: e.publicHost, Port: int(detail.Gamebox.HostPort.Int32),
			TeamID: detail.Team.ID, TeamName: detail.Team.Name,
			TargetName: detail.Target.Name, Round: int(roundRow.Seq),
			Flag: flagPlain, Timeout: e.checkTimeout,
		})
		release()
		if flagPlain != "" {
			last.Stderr = strings.ReplaceAll(last.Stderr, flagPlain, "[REDACTED]")
			last.Message = strings.ReplaceAll(last.Message, flagPlain, "[REDACTED]")
		}
		if last.Stderr != "" {
			e.log.Warn("checker stderr", "gamebox_id", p.GameboxID, "round", roundRow.Seq, "stderr", last.Stderr)
		}
		if err := e.recordCheck(ctx, p, last, attempt); err != nil {
			return err
		}
		if last.Status == checker.StatusOK || attempt == attempts {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
	return nil
}

func (e *Engine) recordCheck(ctx context.Context, p CheckPayload, result checker.Result, attempt int) error {
	if _, err := e.q.InsertCheckResult(ctx, db.InsertCheckResultParams{
		RoundID: p.RoundID, GameboxID: p.GameboxID,
		Status: string(result.Status), Message: truncateMessage(result.Message),
		LatencyMs: int32(result.LatencyMS), Attempt: int32(attempt),
	}); err != nil {
		return fmt.Errorf("记录检查结果失败: %w", err)
	}
	e.pub.Publish(p.EventID, "gameboxes", realtime.Gameboxes{
		Checks: []realtime.CheckState{{
			GameboxID: p.GameboxID, Status: string(result.Status), CheckedAt: time.Now().UTC(),
		}},
	})
	return nil
}

func truncateMessage(raw string) string {
	runes := []rune(raw)
	if len(runes) <= 1024 {
		return raw
	}
	return string(runes[:1024])
}
