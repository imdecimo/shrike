package checker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/target"
)

// Status is the outcome of one checker run.
type Status string

const (
	StatusOK     Status = "ok"
	StatusMumble Status = "mumble"
	StatusDown   Status = "down"
	StatusError  Status = "error"
)

// Input is one checker invocation: the target's public address, the owning
// team, the current round and (for flag injection) the flag to place.
type Input struct {
	Host       string
	Port       int
	TeamID     int64
	TeamName   string
	TargetName string
	Round      int
	Flag       string
	Timeout    time.Duration
}

// Result is the persisted outcome of a check.
type Result struct {
	Status    Status `json:"status"`
	Message   string `json:"message"`
	LatencyMS int64  `json:"latency_ms"`
	ExitCode  int    `json:"exit_code,omitempty"`
	Stderr    string `json:"-"`
}

// Checker runs a health check and, for flag-delivery "checker" targets, puts
// a flag.
type Checker interface {
	Check(ctx context.Context, in Input) Result
	Put(ctx context.Context, in Input) error
}

// ForTarget builds the Checker described by a stored target row.
func ForTarget(t db.Target, checkerDir string) (Checker, error) {
	switch t.CheckerType {
	case "script":
		if !t.CheckerPath.Valid {
			return nil, errors.New("缺少 Checker 脚本路径")
		}
		return NewScript(checkerDir, t.CheckerPath.String)
	case "builtin_http":
		cfg, err := target.ParseBuiltinHTTP(t.CheckerConfig)
		if err != nil {
			return nil, err
		}
		return NewHTTP(cfg), nil
	default:
		return nil, fmt.Errorf("未知 Checker 类型 %q", t.CheckerType)
	}
}
