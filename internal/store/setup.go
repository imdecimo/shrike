package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/awd-arena/internal/store/db"
)

var ErrSetupComplete = errors.New("setup already complete")

// platformAdminLockKey 串行化所有会改变平台管理员数量的操作（首次初始化、禁用用户），
// 使「计数 + 写入」在并发下仍然成立。
const platformAdminLockKey int64 = 20261128

func CreateFirstAdmin(ctx context.Context, pool *pgxpool.Pool, username, passwordHash string) (db.User, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return db.User{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 事务级 advisory lock：让并发初始化串行执行，后到的事务能看到前者已提交的管理员并放弃。
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, platformAdminLockKey); err != nil {
		return db.User{}, err
	}
	q := db.New(tx)
	n, err := q.CountPlatformAdmins(ctx)
	if err != nil {
		return db.User{}, err
	}
	if n > 0 {
		return db.User{}, ErrSetupComplete
	}
	user, err := q.CreateUser(ctx, db.CreateUserParams{
		Username: username, PasswordHash: passwordHash, GlobalRole: "platform_admin",
	})
	if err != nil {
		return db.User{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return db.User{}, err
	}
	return user, nil
}
