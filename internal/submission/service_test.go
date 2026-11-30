package submission

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func seedSubmitEnv(t *testing.T) (*Service, *pgxpool.Pool, db.Event, int64, int64, string) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,round_duration_seconds,flag_format)
		 VALUES ('sub','tok','running',300,'flag') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	var teamID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-blue','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	var targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port,attack_points)
		 VALUES ($1,'web','nginx:latest',80,50) RETURNING id`, eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	var gameboxID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
		eventID, teamID, targetID).Scan(&gameboxID); err != nil {
		t.Fatalf("insert gamebox: %v", err)
	}
	roundRow, err := q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE rounds SET status='running', started_at=now(), ended_at=now()+interval '5 minutes' WHERE id=$1`,
		roundRow.ID); err != nil {
		t.Fatalf("start round: %v", err)
	}
	keyring, err := flag.NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	gen := keyring.Generator("flag")
	plain, hash, cipher, err := gen.Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE gameboxes SET current_flag_ciphertext=$2,current_flag_hash=$3,current_flag_round=1 WHERE id=$1`,
		gameboxID, cipher, hash); err != nil {
		t.Fatalf("set flag: %v", err)
	}
	ev, err := q.GetEvent(ctx, eventID)
	if err != nil {
		t.Fatalf("GetEvent: %v", err)
	}
	return NewService(q, keyring), pool, ev, teamID, gameboxID, plain
}

func TestSubmitValidFlag(t *testing.T) {
	svc, pool, ev, _, gameboxID, plain := seedSubmitEnv(t)
	// The seeded flag belongs to the first team, so only another team can
	// capture it: self submission is a separate (rejected) case.
	var attackerID int64
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Green','inv-green','approved') RETURNING id`,
		ev.ID).Scan(&attackerID); err != nil {
		t.Fatalf("insert attacker team: %v", err)
	}
	res, err := svc.Submit(context.Background(), ev, attackerID, "  "+plain+"  ", "198.51.100.7")
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if !res.Accepted || res.Points != 50 {
		t.Fatalf("result = %+v", res)
	}
	if res.VictimGameboxID != gameboxID {
		t.Fatalf("victim gamebox = %d, want %d", res.VictimGameboxID, gameboxID)
	}
	var ip string
	if err := pool.QueryRow(context.Background(),
		`SELECT ip FROM flag_submissions WHERE id=$1`, res.SubmissionID).Scan(&ip); err != nil {
		t.Fatalf("read submission ip: %v", err)
	}
	if ip != "198.51.100.7" {
		t.Fatalf("stored ip = %q", ip)
	}
}

func TestSubmitSelfAndDuplicateAndNotFound(t *testing.T) {
	svc, pool, ev, teamID, _, plain := seedSubmitEnv(t)
	if _, err := svc.Submit(context.Background(), ev, teamID, plain, "198.51.100.7"); !errors.Is(err, ErrSelf) {
		t.Fatalf("self error = %v", err)
	}
	// A second team submitting the same flag is valid; then duplicate.
	var otherID int64
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Red','inv-red','approved') RETURNING id`,
		ev.ID).Scan(&otherID); err != nil {
		t.Fatalf("insert other team: %v", err)
	}
	if _, err := svc.Submit(context.Background(), ev, otherID, plain, "198.51.100.7"); err != nil {
		t.Fatalf("other submit: %v", err)
	}
	if _, err := svc.Submit(context.Background(), ev, otherID, plain, "198.51.100.7"); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate error = %v", err)
	}
	if _, err := svc.Submit(context.Background(), ev, otherID, "flag{00112233445566778899aabbccddeeff}", "198.51.100.7"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not found error = %v", err)
	}
}

func TestSubmitInvalidFormatAndClosed(t *testing.T) {
	svc, _, ev, teamID, _, _ := seedSubmitEnv(t)
	if _, err := svc.Submit(context.Background(), ev, teamID, "nope", "198.51.100.7"); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("format error = %v", err)
	}
	ev.Status = "paused"
	if _, err := svc.Submit(context.Background(), ev, teamID, "flag{00112233445566778899aabbccddeeff}", "198.51.100.7"); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed error = %v", err)
	}
}
