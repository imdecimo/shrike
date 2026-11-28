package store_test

import (
	"context"
	"testing"

	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestCreateAndGetUser(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()

	created, err := q.CreateUser(ctx, db.CreateUserParams{
		Username:     "Alice",
		PasswordHash: "hash",
		GlobalRole:   "user",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	got, err := q.GetUserByUsername(ctx, "alice")
	if err != nil {
		t.Fatalf("GetUserByUsername(case-insensitive): %v", err)
	}
	if got.ID != created.ID {
		t.Fatalf("id mismatch: %d != %d", got.ID, created.ID)
	}

	admins, err := q.CountPlatformAdmins(ctx)
	if err != nil || admins != 0 {
		t.Fatalf("CountPlatformAdmins = %d, %v", admins, err)
	}
}
