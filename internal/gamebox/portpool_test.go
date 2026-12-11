package gamebox

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/store/storetest"
)

func m2SeedEventTarget(t *testing.T, pool *pgxpool.Pool) (eventID, targetID int64) {
	t.Helper()
	ctx := context.Background()
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token) VALUES ('ports', 'tok') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id, name, image, internal_port) VALUES ($1, 'web', 'nginx:latest', 80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	return eventID, targetID
}

func m2SeedGamebox(t *testing.T, pool *pgxpool.Pool, eventID, targetID int64, team string) int64 {
	t.Helper()
	ctx := context.Background()
	var teamID, gameboxID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id, name, invite_code, status) VALUES ($1,$2,$3,'approved') RETURNING id`,
		eventID, team, "inv-"+team).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id, team_id, target_id) VALUES ($1,$2,$3) RETURNING id`,
		eventID, teamID, targetID).Scan(&gameboxID); err != nil {
		t.Fatalf("insert gamebox: %v", err)
	}
	return gameboxID
}

func testAllocate(pool *pgxpool.Pool, p PortPool, eventID, gameboxID int64, kind string) (int32, error) {
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	port, err := p.Allocate(ctx, tx, eventID, gameboxID, kind)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return port, nil
}

func TestPortPoolAllocatesSequentiallyAndReusesReleasedPort(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, targetID := m2SeedEventTarget(t, pool)
	p := PortPool{Start: 19280, End: 19282}
	ids := []int64{
		m2SeedGamebox(t, pool, eventID, targetID, "a"),
		m2SeedGamebox(t, pool, eventID, targetID, "b"),
		m2SeedGamebox(t, pool, eventID, targetID, "c"),
		m2SeedGamebox(t, pool, eventID, targetID, "d"),
	}
	for i, want := range []int32{19280, 19281, 19282} {
		got, err := testAllocate(pool, p, eventID, ids[i], "service")
		if err != nil {
			t.Fatalf("allocate %d: %v", i, err)
		}
		if got != want {
			t.Fatalf("port %d = %d, want %d", i, got, want)
		}
	}
	if _, err := testAllocate(pool, p, eventID, ids[3], "service"); !errors.Is(err, ErrPortsExhausted) {
		t.Fatalf("exhausted allocation error = %v, want ErrPortsExhausted", err)
	}

	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin release: %v", err)
	}
	if err := p.Release(ctx, tx, ids[1]); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit release: %v", err)
	}
	got, err := testAllocate(pool, p, eventID, ids[3], "service")
	if err != nil {
		t.Fatalf("reallocate: %v", err)
	}
	if got != 19281 {
		t.Fatalf("reallocated port = %d, want 19281", got)
	}
}

func TestPortPoolConcurrentAllocationsAreUnique(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, targetID := m2SeedEventTarget(t, pool)
	const n = 8
	ids := make([]int64, n)
	for i := 0; i < n; i++ {
		ids[i] = m2SeedGamebox(t, pool, eventID, targetID, "team-"+string(rune('a'+i)))
	}
	p := PortPool{Start: 19300, End: 19307}
	ports := make(chan int32, n)
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			port, err := testAllocate(pool, p, eventID, id, "service")
			if err != nil {
				errs <- err
				return
			}
			ports <- port
		}(ids[i])
	}
	wg.Wait()
	close(errs)
	close(ports)
	for err := range errs {
		t.Fatalf("concurrent allocate: %v", err)
	}
	seen := map[int32]bool{}
	for port := range ports {
		if seen[port] {
			t.Fatalf("duplicate port %d", port)
		}
		seen[port] = true
	}
	if len(seen) != n {
		t.Fatalf("allocated %d ports, want %d", len(seen), n)
	}
	for port := range seen {
		var owner int64
		if err := pool.QueryRow(context.Background(),
			`SELECT gamebox_id FROM port_allocations WHERE port=$1`, port).Scan(&owner); err != nil {
			t.Fatalf("load owner for %d: %v", port, err)
		}
		if owner == 0 {
			t.Fatalf("port %d has no gamebox owner", port)
		}
	}
}

func TestPortPoolRejectsInvalidGamebox(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := m2SeedEventTarget(t, pool)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := (PortPool{Start: 19320, End: 19321}).Allocate(ctx, tx, eventID, 0, "service"); err == nil {
		t.Fatalf("allocation without gamebox id should fail")
	}
	if _, err := (PortPool{Start: 19320, End: 19321}).Allocate(ctx, tx, eventID, 1, "bogus"); err == nil {
		t.Fatalf("allocation with unknown kind should fail")
	}
}

func TestPortFree(t *testing.T) {
	if !PortFree(19340) {
		t.Skip("19340 is occupied on this host; skipping port-free assertion")
	}
	ln, err := net.Listen("tcp", "0.0.0.0:19340")
	if err != nil {
		t.Skipf("cannot bind 19340: %v", err)
	}
	defer func() { _ = ln.Close() }()
	if PortFree(19340) {
		t.Fatalf("bound port reported free")
	}
}
