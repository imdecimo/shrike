package gamebox

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestProvisionLockedAndDetails(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")
	svc := newTestService(pool, NewFake(), PortPool{Start: 19300, End: 19310})

	unlock, err := svc.AcquireEventLock(context.Background(), eventID)
	if err != nil {
		t.Fatalf("AcquireEventLock: %v", err)
	}
	report, err := svc.ProvisionLocked(context.Background(), eventID)
	if err != nil {
		t.Fatalf("ProvisionLocked: %v", err)
	}
	unlock()
	if report.Created != 1 {
		t.Fatalf("report = %+v", report)
	}
	details, err := svc.DetailsForEvent(context.Background(), eventID)
	if err != nil || len(details) != 1 {
		t.Fatalf("DetailsForEvent = %+v, %v", details, err)
	}
	if details[0].Team.Name != "Blue" || details[0].Target.Name != "web" {
		t.Fatalf("detail = %+v", details[0])
	}
	if err := svc.WriteFile(context.Background(), details[0].Gamebox.ID, "/flag", []byte("flag{x}\n")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}
