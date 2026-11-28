package store_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/decimo/awd-arena/internal/store"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestCannotDisableLastAdmin(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()

	admin, err := q.CreateUser(ctx, db.CreateUserParams{
		Username: "root", PasswordHash: "hash", GlobalRole: "platform_admin",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	if _, err := store.SetUserDisabledSafe(ctx, pool, admin.ID, true); !errors.Is(err, store.ErrLastAdmin) {
		t.Fatalf("err = %v, want ErrLastAdmin", err)
	}

	_, err = q.CreateUser(ctx, db.CreateUserParams{
		Username: "root2", PasswordHash: "hash", GlobalRole: "platform_admin",
	})
	if err != nil {
		t.Fatalf("CreateUser second admin: %v", err)
	}
	if _, err := store.SetUserDisabledSafe(ctx, pool, admin.ID, true); err != nil {
		t.Fatalf("disable with two admins: %v", err)
	}
}

func TestSetUserDisabledSafeUnknownUser(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()

	if _, err := store.SetUserDisabledSafe(ctx, pool, 4242, true); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("err = %v, want pgx.ErrNoRows", err)
	}
}

// 两个管理员被并发禁用时，advisory lock 必须让两次事务串行，只允许禁用其中一个。
func TestConcurrentDisableKeepsOneAdmin(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()

	ids := make([]int64, 0, 2)
	for _, name := range []string{"admin-a", "admin-b"} {
		u, err := q.CreateUser(ctx, db.CreateUserParams{
			Username: name, PasswordHash: "hash", GlobalRole: "platform_admin",
		})
		if err != nil {
			t.Fatalf("CreateUser %s: %v", name, err)
		}
		ids = append(ids, u.ID)
	}

	var wg sync.WaitGroup
	errs := make(chan error, len(ids))
	for _, id := range ids {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			_, err := store.SetUserDisabledSafe(ctx, pool, id, true)
			errs <- err
		}(id)
	}
	wg.Wait()
	close(errs)

	succeeded, blocked := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, store.ErrLastAdmin):
			blocked++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if succeeded != 1 || blocked != 1 {
		t.Fatalf("succeeded=%d blocked=%d, want 1/1", succeeded, blocked)
	}
	if n, err := q.CountPlatformAdmins(ctx); err != nil || n != 1 {
		t.Fatalf("active admins = %d, %v, want 1", n, err)
	}
}
