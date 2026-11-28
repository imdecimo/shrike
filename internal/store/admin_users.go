package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/awd-arena/internal/store/db"
)

var ErrLastAdmin = errors.New("cannot disable the last active platform admin")

// SetUserDisabledSafe 在事务内读取目标用户并（禁用时）重新统计活跃管理员数量，
// 与 CreateFirstAdmin 共用 advisory lock，保证并发下不会把平台清零成无管理员状态。
func SetUserDisabledSafe(ctx context.Context, pool *pgxpool.Pool, id int64, disabled bool) (db.User, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return db.User{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, platformAdminLockKey); err != nil {
		return db.User{}, err
	}
	q := db.New(tx)
	target, err := q.GetUserByID(ctx, id)
	if err != nil {
		return db.User{}, err
	}
	if disabled && target.GlobalRole == "platform_admin" {
		n, err := q.CountPlatformAdmins(ctx)
		if err != nil {
			return db.User{}, err
		}
		if n <= 1 {
			return db.User{}, ErrLastAdmin
		}
	}
	if err := q.SetUserDisabled(ctx, db.SetUserDisabledParams{ID: id, Disabled: disabled}); err != nil {
		return db.User{}, err
	}
	target.Disabled = disabled
	if err := tx.Commit(ctx); err != nil {
		return db.User{}, err
	}
	return target, nil
}
