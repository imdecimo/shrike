package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestCreateGetDeleteSession(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()

	user, err := q.CreateUser(ctx, db.CreateUserParams{
		Username: "alice", PasswordHash: "hash", GlobalRole: "user",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	s, _ := auth.NewSession()
	expires := time.Now().Add(auth.SessionTTL)
	if err := q.CreateSession(ctx, db.CreateSessionParams{
		ID: s.TokenHash, UserID: user.ID, CsrfToken: s.CSRFToken,
		Ip: "127.0.0.1", UserAgent: "test", ExpiresAt: pgtype.Timestamptz{Time: expires, Valid: true},
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	row, err := q.GetSession(ctx, s.TokenHash)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if row.Username != "alice" || row.CsrfToken != s.CSRFToken {
		t.Fatalf("unexpected session row: %+v", row)
	}

	if err := q.DeleteSession(ctx, s.TokenHash); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := q.GetSession(ctx, s.TokenHash); err == nil {
		t.Fatalf("session should be gone")
	}
}
