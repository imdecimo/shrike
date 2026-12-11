package gamebox

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/credential"
	"github.com/decimo/shrike/internal/store/storetest"
)

func seedServiceEvent(t *testing.T, pool *pgxpool.Pool, status string) (eventID, targetID int64) {
	t.Helper()
	ctx := context.Background()
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token, status) VALUES ('m2', gen_random_uuid()::text, $1) RETURNING id`,
		status).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id, name, image, internal_port, enabled)
		 VALUES ($1, 'web', 'nginx:latest', 80, true) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	return eventID, targetID
}

func seedTeam(t *testing.T, pool *pgxpool.Pool, eventID int64, name, status string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO teams (event_id, name, invite_code, status) VALUES ($1,$2,$3,$4) RETURNING id`,
		eventID, name, "inv-"+name, status).Scan(&id); err != nil {
		t.Fatalf("insert team %s: %v", name, err)
	}
	return id
}

func newTestService(pool *pgxpool.Pool, rt Runtime, ports PortPool) *Service {
	return NewService(ServiceConfig{
		Pool: pool, Runtime: rt, Ports: ports, Concurrency: 2,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Credentials: testCredentials,
	})
}

var testCredentials = func() *credential.Keyring {
	k, err := credential.NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		panic(err)
	}
	return k
}()

func TestProvisionCreatesOnlyApprovedTeamsAndEnabledTargets(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, targetID := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	seedTeam(t, pool, eventID, "Red", "approved")
	seedTeam(t, pool, eventID, "Pending", "pending")
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO targets (event_id, name, image, internal_port, enabled)
		 VALUES ($1, 'disabled', 'nginx:latest', 81, false)`, eventID); err != nil {
		t.Fatalf("insert disabled target: %v", err)
	}

	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19000, End: 19010})
	report, err := svc.Provision(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if report.Created != 2 || report.Failed != 0 {
		t.Fatalf("report = %+v, want 2 created", report)
	}
	boxes, err := svc.List(context.Background(), eventID)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(boxes) != 2 {
		t.Fatalf("gameboxes = %d, want 2", len(boxes))
	}
	ports := map[int32]bool{}
	for _, gb := range boxes {
		if gb.Status != "running" || gb.ContainerID == "" || gb.HostPort == nil {
			t.Fatalf("gamebox = %+v, want running with container and port", gb)
		}
		if ports[*gb.HostPort] {
			t.Fatalf("duplicate host port %d", *gb.HostPort)
		}
		ports[*gb.HostPort] = true
		if gb.TargetID != targetID {
			t.Fatalf("target_id = %d, want %d", gb.TargetID, targetID)
		}
	}
	if fake.CreateCalls() != 2 {
		t.Fatalf("Create calls = %d, want 2", fake.CreateCalls())
	}
}

func TestProvisionIsIdempotent(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19020, End: 19030})

	if _, err := svc.Provision(context.Background(), eventID); err != nil {
		t.Fatalf("first Provision: %v", err)
	}
	report, err := svc.Provision(context.Background(), eventID)
	if err != nil {
		t.Fatalf("second Provision: %v", err)
	}
	if report.Created != 0 || report.Skipped != 1 {
		t.Fatalf("second report = %+v, want 0 created / 1 skipped", report)
	}
	if fake.CreateCalls() != 1 {
		t.Fatalf("Create calls = %d, want 1", fake.CreateCalls())
	}
}

func TestProvisionRejectsDraftEvent(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "draft")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 19040, End: 19050})
	if _, err := svc.Provision(context.Background(), eventID); !errors.Is(err, ErrEventState) {
		t.Fatalf("Provision draft error = %v, want ErrEventState", err)
	}
	var count int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM gameboxes WHERE event_id=$1`, eventID).Scan(&count); err != nil {
		t.Fatalf("count gameboxes: %v", err)
	}
	if count != 0 {
		t.Fatalf("draft provision created %d gameboxes", count)
	}
}

func TestProvisionPartialFailureMarksErrorAndRetries(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	fake.CreateErr = errors.New("docker down")
	svc := newTestService(pool, fake, PortPool{Start: 19060, End: 19070})

	report, err := svc.Provision(context.Background(), eventID)
	if err == nil {
		t.Fatalf("Provision with failing runtime should return error")
	}
	if report.Failed != 1 {
		t.Fatalf("report = %+v, want 1 failed", report)
	}
	boxes, _ := svc.List(context.Background(), eventID)
	if len(boxes) != 1 || boxes[0].Status != "error" || !strings.Contains(boxes[0].LastError, "docker down") {
		t.Fatalf("gamebox after failure = %+v", boxes)
	}

	fake.CreateErr = nil
	report, err = svc.Provision(context.Background(), eventID)
	if err != nil {
		t.Fatalf("retry Provision: %v", err)
	}
	if report.Created != 1 {
		t.Fatalf("retry report = %+v, want 1 created", report)
	}
	boxes, _ = svc.List(context.Background(), eventID)
	if boxes[0].Status != "running" {
		t.Fatalf("retried gamebox status = %q, want running", boxes[0].Status)
	}
}

func TestProvisionPortExhaustionMarksError(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	seedTeam(t, pool, eventID, "Red", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 19080, End: 19080})

	report, err := svc.Provision(context.Background(), eventID)
	if err == nil {
		t.Fatalf("Provision with one port and two boxes should fail")
	}
	if report.Created != 1 || report.Failed != 1 {
		t.Fatalf("report = %+v, want 1 created / 1 failed", report)
	}
	var failed int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM gameboxes WHERE event_id=$1 AND status='error'`, eventID).Scan(&failed); err != nil {
		t.Fatalf("count error boxes: %v", err)
	}
	if failed != 1 {
		t.Fatalf("error gameboxes = %d, want 1", failed)
	}
}

func TestProvisionWritesAuditLogs(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 19100, End: 19110})
	if _, err := svc.Provision(context.Background(), eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	var actions []string
	rows, err := pool.Query(context.Background(),
		`SELECT action FROM audit_logs WHERE event_id=$1 ORDER BY id`, eventID)
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatalf("scan action: %v", err)
		}
		actions = append(actions, action)
	}
	if len(actions) != 1 || actions[0] != "gamebox.created" {
		t.Fatalf("audit actions = %v, want [gamebox.created]", actions)
	}
}

// portConflictRuntime rejects the first Create the way Docker reports a host
// port that another process already holds; later calls go to the Fake.
type portConflictRuntime struct {
	*Fake
	mu   sync.Mutex
	fail bool
}

func (r *portConflictRuntime) Create(ctx context.Context, spec Spec) (Handle, error) {
	r.mu.Lock()
	fail := r.fail
	r.fail = false
	r.mu.Unlock()
	if fail {
		return Handle{}, errors.New("ports are not available: port is already allocated")
	}
	return r.Fake.Create(ctx, spec)
}

func TestProvisionReallocatesOnPortConflict(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	rt := &portConflictRuntime{Fake: fake, fail: true}
	svc := newTestService(pool, rt, PortPool{Start: 19120, End: 19130})

	report, err := svc.Provision(context.Background(), eventID)
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if report.Created != 1 || report.Failed != 0 {
		t.Fatalf("report = %+v, want 1 created", report)
	}
	boxes, err := svc.List(context.Background(), eventID)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(boxes) != 1 || boxes[0].Status != "running" || boxes[0].HostPort == nil {
		t.Fatalf("gamebox = %+v, want running with port", boxes)
	}
	if *boxes[0].HostPort != 19121 {
		t.Fatalf("host_port = %d, want 19121 (reallocated after conflict)", *boxes[0].HostPort)
	}
	if fake.CreateCalls() != 1 {
		t.Fatalf("successful Create calls = %d, want 1", fake.CreateCalls())
	}
	var ports []int32
	rows, err := pool.Query(context.Background(),
		`SELECT port FROM port_allocations WHERE gamebox_id=$1 ORDER BY port`, boxes[0].ID)
	if err != nil {
		t.Fatalf("query allocations: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var port int32
		if err := rows.Scan(&port); err != nil {
			t.Fatalf("scan port: %v", err)
		}
		ports = append(ports, port)
	}
	if len(ports) != 1 || ports[0] != 19121 {
		t.Fatalf("port allocations = %v, want [19121]", ports)
	}
}

func TestProvisionConcurrentCallsCreateOneGamebox(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19140, End: 19150})

	reports := make([]ProvisionReport, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			reports[i], errs[i] = svc.Provision(context.Background(), eventID)
		}(i)
	}
	close(start)
	wg.Wait()

	created, skipped := 0, 0
	for i, report := range reports {
		if errs[i] != nil {
			t.Fatalf("Provision %d: %v", i, errs[i])
		}
		created += report.Created
		skipped += report.Skipped
	}
	if created != 1 || skipped != 1 {
		t.Fatalf("reports = %+v, want exactly one created and one skipped", reports)
	}
	if fake.CreateCalls() != 1 {
		t.Fatalf("Create calls = %d, want 1", fake.CreateCalls())
	}
	var boxes, allocations int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM gameboxes WHERE event_id=$1`, eventID).Scan(&boxes); err != nil {
		t.Fatalf("count gameboxes: %v", err)
	}
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM port_allocations WHERE event_id=$1`, eventID).Scan(&allocations); err != nil {
		t.Fatalf("count allocations: %v", err)
	}
	if boxes != 1 || allocations != 1 {
		t.Fatalf("gameboxes = %d, allocations = %d, want 1 and 1", boxes, allocations)
	}
}
