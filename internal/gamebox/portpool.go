package gamebox

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

var ErrPortsExhausted = errors.New("gamebox: 端口池已耗尽")

// PortPool allocates host ports from a fixed inclusive range. Allocation is a
// single INSERT ... SELECT ... ON CONFLICT DO NOTHING, so two concurrent
// transactions can never hold the same port; the loser retries from the
// beginning of the range.
type PortPool struct {
	Start       int32
	End         int32
	MaxAttempts int
}

// validPortKind reports whether kind names one of the two published ports.
func validPortKind(kind string) bool {
	return kind == "service" || kind == "ssh"
}

func (p PortPool) Allocate(ctx context.Context, tx pgx.Tx, eventID, gameboxID int64, kind string) (int32, error) {
	if gameboxID <= 0 {
		return 0, errors.New("gamebox: 端口分配需要有效实例 ID")
	}
	if !validPortKind(kind) {
		return 0, fmt.Errorf("gamebox: 未知端口类型 %q", kind)
	}
	start, end := p.Start, p.End
	if start == 0 {
		start = 20000
		end = 30000
	}
	if start < 1024 || end > 65535 || start > end {
		return 0, fmt.Errorf("gamebox: 端口池范围无效 %d-%d", start, end)
	}
	attempts := p.MaxAttempts
	if attempts <= 0 {
		attempts = 50
	}
	q := db.New(tx)
	for i := 0; i < attempts; i++ {
		port, err := q.AllocatePort(ctx, db.AllocatePortParams{
			EventID:   eventID,
			GameboxID: pgtype.Int8{Int64: gameboxID, Valid: true},
			Kind:      kind,
			StartPort: start,
			EndPort:   end,
		})
		switch {
		case err == nil:
			return port, nil
		case errors.Is(err, pgx.ErrNoRows):
			continue
		default:
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				continue
			}
			return 0, err
		}
	}
	return 0, fmt.Errorf("%w: %d-%d", ErrPortsExhausted, start, end)
}

func (p PortPool) Release(ctx context.Context, tx pgx.Tx, gameboxID int64) error {
	return db.New(tx).DeletePortAllocationsForGamebox(ctx, gameboxID)
}

// PortFree reports whether the current process can bind the port. When the
// platform runs in a container this checks the container's network namespace,
// not the host, so it is only a hint: Docker's create error is authoritative
// and callers reallocate once on a port conflict.
func PortFree(port int32) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}
