package gamebox

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestReconcileMarksMissingStoppedAndOrphans(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	seedTeam(t, pool, eventID, "Red", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19000, End: 19010})
	if _, err := svc.Provision(context.Background(), eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	boxes, _ := svc.List(context.Background(), eventID)
	if len(boxes) != 2 {
		t.Fatalf("boxes = %d, want 2", len(boxes))
	}
	if err := fake.RemoveContainer(boxes[0].ContainerID); err != nil {
		t.Fatalf("remove container: %v", err)
	}
	if err := fake.Stop(context.Background(), Handle{ContainerID: boxes[1].ContainerID}); err != nil {
		t.Fatalf("stop container: %v", err)
	}

	report, err := svc.ReconcileEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("ReconcileEvent: %v", err)
	}
	if report.Checked != 2 || report.Missing != 1 || report.Stopped != 1 {
		t.Fatalf("report = %+v, want checked=2 missing=1 stopped=1", report)
	}
	boxes, _ = svc.List(context.Background(), eventID)
	for _, box := range boxes {
		if box.ID == boxes[0].ID && box.Status != "error" {
			t.Fatalf("missing container box status = %q, want error", box.Status)
		}
	}
}

func TestReconcileFixesPortMismatch(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19020, End: 19030})
	box := provisionOneBox(t, svc, eventID)

	newPort := int32(19025)
	if err := fake.SetHostPort(box.ContainerID, newPort); err != nil {
		t.Fatalf("set host port: %v", err)
	}
	report, err := svc.ReconcileEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("ReconcileEvent: %v", err)
	}
	if len(report.PortMismatches) != 1 || report.PortMismatches[0].Actual != newPort {
		t.Fatalf("port mismatches = %+v", report.PortMismatches)
	}
	var dbPort int32
	if err := pool.QueryRow(context.Background(),
		`SELECT host_port FROM gameboxes WHERE id=$1`, box.ID).Scan(&dbPort); err != nil {
		t.Fatalf("load port: %v", err)
	}
	if dbPort != newPort {
		t.Fatalf("db port = %d, want %d", dbPort, newPort)
	}
	var allocated int32
	if err := pool.QueryRow(context.Background(),
		`SELECT port FROM port_allocations WHERE gamebox_id=$1`, box.ID).Scan(&allocated); err != nil {
		t.Fatalf("load allocation: %v", err)
	}
	if allocated != newPort {
		t.Fatalf("allocation = %d, want %d", allocated, newPort)
	}
}

func TestReconcileReportsOrphanContainers(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19040, End: 19050})
	provisionOneBox(t, svc, eventID)
	orphanSpec := Spec{EventID: eventID, TeamID: 999, TargetID: 999, Image: "nginx:latest", InternalPort: 80, NetworkName: eventNetworkName(eventID)}
	if _, err := fake.Create(context.Background(), orphanSpec); err != nil {
		t.Fatalf("create orphan: %v", err)
	}
	report, err := svc.ReconcileEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("ReconcileEvent: %v", err)
	}
	if len(report.Orphans) != 1 {
		t.Fatalf("orphans = %v, want 1", report.Orphans)
	}
}

func TestReconcileMarksStaleCreatingAsError(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, targetID := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 19060, End: 19070})
	// Simulate a crash after BeginGameboxProvision but before container create.
	box := m2SeedGamebox(t, pool, eventID, targetID, "stale")
	if _, err := pool.Exec(context.Background(),
		`UPDATE gameboxes SET status='creating' WHERE id=$1`, box); err != nil {
		t.Fatalf("mark creating: %v", err)
	}
	report, err := svc.ReconcileEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("ReconcileEvent: %v", err)
	}
	if report.Errors != 1 {
		t.Fatalf("report = %+v, want 1 error", report)
	}
	var status string
	if err := pool.QueryRow(context.Background(),
		`SELECT status FROM gameboxes WHERE id=$1`, box).Scan(&status); err != nil {
		t.Fatalf("load status: %v", err)
	}
	if status != "error" {
		t.Fatalf("stale status = %q, want error", status)
	}
}

func TestReconcileAllSkipsDraftEvents(t *testing.T) {
	pool := storetest.NewDB(t)
	draftID, _ := seedServiceEvent(t, pool, "draft")
	readyID, _ := seedServiceEvent(t, pool, "ready")
	seedTeam(t, pool, readyID, "Blue", "approved")
	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19080, End: 19090})
	if _, err := svc.Provision(context.Background(), readyID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	report, err := svc.ReconcileAll(context.Background())
	if err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	if report.Checked != 1 {
		t.Fatalf("checked = %d, want 1 (draft skipped, ready reconciled)", report.Checked)
	}
	_ = draftID
}
