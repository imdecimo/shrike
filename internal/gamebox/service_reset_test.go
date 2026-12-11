package gamebox

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func provisionOneBox(t *testing.T, svc *Service, eventID int64) GameboxView {
	t.Helper()
	if _, err := svc.Provision(context.Background(), eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	boxes, err := svc.List(context.Background(), eventID)
	if err != nil || len(boxes) != 1 {
		t.Fatalf("List = %+v, %v", boxes, err)
	}
	return boxes[0]
}

func TestResetReusesPortAndReplacesContainer(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19120, End: 19130})
	before := provisionOneBox(t, svc, eventID)

	res, err := svc.Reset(context.Background(), before.ID, nil)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if res.PortChanged {
		t.Fatalf("port changed unexpectedly: %+v", res)
	}
	if res.ContainerID == before.ContainerID {
		t.Fatalf("container id unchanged: %s", res.ContainerID)
	}
	if res.HostPort != *before.HostPort {
		t.Fatalf("host port = %d, want %d", res.HostPort, *before.HostPort)
	}
	after, _ := svc.List(context.Background(), eventID)
	if after[0].Status != "running" || after[0].ContainerID != res.ContainerID {
		t.Fatalf("after reset = %+v", after[0])
	}
}

func TestResetReallocatesWhenPortIsBusy(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19140, End: 19150})
	before := provisionOneBox(t, svc, eventID)

	// A pre-existing SSH allocation must survive a service-port reallocation.
	const sshPort = int32(19151)
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO port_allocations (port, event_id, gamebox_id, kind) VALUES ($1,$2,$3,'ssh')`,
		sshPort, eventID, before.ID); err != nil {
		t.Fatalf("seed ssh allocation: %v", err)
	}

	ln, err := net.Listen("tcp", "0.0.0.0:"+strconv.Itoa(int(*before.HostPort)))
	if err != nil {
		t.Skipf("cannot occupy gamebox port: %v", err)
	}
	defer func() { _ = ln.Close() }()

	res, err := svc.Reset(context.Background(), before.ID, nil)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if !res.PortChanged || res.HostPort == *before.HostPort {
		t.Fatalf("reset result = %+v, want a different port", res)
	}

	var keptSSHPort int32
	if err := pool.QueryRow(context.Background(),
		`SELECT port FROM port_allocations WHERE gamebox_id=$1 AND kind='ssh'`,
		before.ID).Scan(&keptSSHPort); err != nil {
		t.Fatalf("ssh allocation lost after reallocation: %v", err)
	}
	if keptSSHPort != sshPort {
		t.Fatalf("ssh port = %d, want %d", keptSSHPort, sshPort)
	}
	var serviceCount int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM port_allocations WHERE gamebox_id=$1 AND kind='service'`,
		before.ID).Scan(&serviceCount); err != nil {
		t.Fatalf("count service allocations: %v", err)
	}
	if serviceCount != 1 {
		t.Fatalf("service allocations = %d, want 1", serviceCount)
	}
	var servicePort int32
	if err := pool.QueryRow(context.Background(),
		`SELECT port FROM port_allocations WHERE gamebox_id=$1 AND kind='service'`,
		before.ID).Scan(&servicePort); err != nil {
		t.Fatalf("read service allocation: %v", err)
	}
	if servicePort != res.HostPort || servicePort == *before.HostPort {
		t.Fatalf("service port = %d (reset port %d, old %d), want the new reallocated port",
			servicePort, res.HostPort, *before.HostPort)
	}
}

func TestResetConcurrentOnlyOneWins(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19160, End: 19170})
	before := provisionOneBox(t, svc, eventID)

	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := svc.Reset(context.Background(), before.ID, nil)
			errs <- err
		}()
	}
	var busy, ok int
	for i := 0; i < 2; i++ {
		err := <-errs
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrBusy):
			busy++
		default:
			t.Fatalf("unexpected reset error: %v", err)
		}
	}
	if ok != 1 || busy != 1 {
		t.Fatalf("reset outcomes = %d ok / %d busy, want 1/1", ok, busy)
	}
}

func TestResetRejectsCreatingGamebox(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 19180, End: 19190})
	box := provisionOneBox(t, svc, eventID)
	if _, err := pool.Exec(context.Background(),
		`UPDATE gameboxes SET status='creating' WHERE id=$1`, box.ID); err != nil {
		t.Fatalf("mark creating: %v", err)
	}
	if _, err := svc.Reset(context.Background(), box.ID, nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("reset creating box error = %v, want ErrBusy", err)
	}
}

func TestTeardownStopThenRemove(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19200, End: 19210})
	box := provisionOneBox(t, svc, eventID)

	report, err := svc.Teardown(context.Background(), eventID, false)
	if err != nil {
		t.Fatalf("stop teardown: %v", err)
	}
	if report.Stopped != 1 {
		t.Fatalf("stop report = %+v", report)
	}
	boxes, _ := svc.List(context.Background(), eventID)
	if boxes[0].Status != "stopped" || boxes[0].HostPort == nil {
		t.Fatalf("after stop = %+v", boxes[0])
	}

	report, err = svc.Teardown(context.Background(), eventID, true)
	if err != nil {
		t.Fatalf("remove teardown: %v", err)
	}
	if report.Removed != 1 {
		t.Fatalf("remove report = %+v", report)
	}
	boxes, _ = svc.List(context.Background(), eventID)
	if len(boxes) != 0 {
		t.Fatalf("removed gameboxes still listed: %+v", boxes)
	}
	var ports int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM port_allocations WHERE event_id=$1`, eventID).Scan(&ports); err != nil {
		t.Fatalf("count ports: %v", err)
	}
	if ports != 0 {
		t.Fatalf("ports left allocated = %d", ports)
	}
	if fake.CreateCalls() != 1 {
		t.Fatalf("teardown created a container")
	}
	if _, err := fake.Inspect(context.Background(), Handle{ContainerID: box.ContainerID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("container still present: %v", err)
	}
}

func TestTeardownArchivedJobForcesRemove(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19220, End: 19230})
	provisionOneBox(t, svc, eventID)
	if _, err := pool.Exec(context.Background(),
		`UPDATE events SET status='archived' WHERE id=$1`, eventID); err != nil {
		t.Fatalf("archive event: %v", err)
	}
	payload := []byte(`{"event_id":` + strconv.FormatInt(eventID, 10) + `,"remove":false}`)
	if err := svc.HandleTeardownJob(context.Background(), payload); err != nil {
		t.Fatalf("HandleTeardownJob: %v", err)
	}
	boxes, _ := svc.List(context.Background(), eventID)
	if len(boxes) != 0 {
		t.Fatalf("archived job did not remove gameboxes: %+v", boxes)
	}
}

func TestHandleProvisionJobProvisions(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 19240, End: 19250})

	payload := []byte(`{"event_id":` + strconv.FormatInt(eventID, 10) + `}`)
	if err := svc.HandleProvisionJob(context.Background(), payload); err != nil {
		t.Fatalf("HandleProvisionJob: %v", err)
	}
	boxes, _ := svc.List(context.Background(), eventID)
	if len(boxes) != 1 || boxes[0].Status != "running" {
		t.Fatalf("boxes after provision job = %+v", boxes)
	}
	if err := svc.HandleProvisionJob(context.Background(), []byte(`{}`)); err == nil {
		t.Fatalf("HandleProvisionJob without event_id should fail")
	}
}

func TestEnqueueTeardownSetsKindAndPayload(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	q := db.New(pool)
	runAt := time.Now().Add(time.Minute).UTC()

	job, err := EnqueueTeardown(context.Background(), q, eventID, true, runAt)
	if err != nil {
		t.Fatalf("EnqueueTeardown remove: %v", err)
	}
	if job.Kind != JobKindTeardown || !job.RunAt.Valid || job.RunAt.Time.Unix() != runAt.Unix() {
		t.Fatalf("remove job = %+v", job)
	}
	var p TeardownPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if p.EventID != eventID || !p.Remove {
		t.Fatalf("remove payload = %+v", p)
	}

	job, err = EnqueueTeardown(context.Background(), q, eventID, false, runAt)
	if err != nil {
		t.Fatalf("EnqueueTeardown stop: %v", err)
	}
	if job.Kind != JobKindStop {
		t.Fatalf("stop job kind = %q, want %q", job.Kind, JobKindStop)
	}
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if p.Remove {
		t.Fatalf("stop payload = %+v, want remove=false", p)
	}
}

// TestResetEventArchivedAfterClaimMarksError drives the failure that happens
// after BeginGameboxReset has already moved the row to creating: the event is
// archived while Reset waits for the per-event lock. The row must not be left
// in creating, or reset/provision would refuse it until a reconcile.
func TestResetEventArchivedAfterClaimMarksError(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 19260, End: 19270})
	box := provisionOneBox(t, svc, eventID)

	var once sync.Once
	unlock, err := svc.lockEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("lock event: %v", err)
	}
	release := func() { once.Do(unlock) }
	defer release()

	errs := make(chan error, 1)
	go func() {
		_, err := svc.Reset(context.Background(), box.ID, nil)
		errs <- err
	}()

	waitGameboxClaimed(t, pool, box.ID)
	if _, err := pool.Exec(context.Background(),
		`UPDATE events SET status='archived' WHERE id=$1`, eventID); err != nil {
		t.Fatalf("archive event: %v", err)
	}
	release()

	select {
	case err := <-errs:
		if !errors.Is(err, ErrEventState) {
			t.Fatalf("Reset error = %v, want ErrEventState", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("Reset did not return")
	}

	var status string
	if err := pool.QueryRow(context.Background(),
		`SELECT status FROM gameboxes WHERE id=$1`, box.ID).Scan(&status); err != nil {
		t.Fatalf("load status: %v", err)
	}
	if status != "error" {
		t.Fatalf("gamebox status = %q, want error (must not stay creating)", status)
	}
}

func waitGameboxClaimed(t *testing.T, pool *pgxpool.Pool, gameboxID int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var status string
		if err := pool.QueryRow(context.Background(),
			`SELECT status FROM gameboxes WHERE id=$1`, gameboxID).Scan(&status); err != nil {
			t.Fatalf("poll status: %v", err)
		}
		if status == "creating" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("gamebox never reached creating, last status %q", status)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
