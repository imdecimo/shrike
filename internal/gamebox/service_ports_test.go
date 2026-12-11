package gamebox

import (
	"context"
	"net"
	"strconv"
	"testing"

	dockertypes "github.com/docker/docker/api/types"
	"github.com/docker/go-connections/nat"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestFakePublishesSSHPort(t *testing.T) {
	f := NewFake()
	h, err := f.Create(context.Background(), Spec{
		InternalPort: 80, SSHInternalPort: 22, HostPort: 20001, SSHHostPort: 20301,
		NetworkName: "awd-evt-1",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if h.HostPort != 20001 || h.SSHHostPort != 20301 {
		t.Fatalf("handle = %+v", h)
	}
	st, err := f.Inspect(context.Background(), h)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if st.HostPort != 20001 || st.SSHHostPort != 20301 {
		t.Fatalf("state = %+v", st)
	}
}

func TestFakeWithoutSSHHasNoSSHPort(t *testing.T) {
	f := NewFake()
	h, err := f.Create(context.Background(), Spec{
		InternalPort: 80, HostPort: 20011, NetworkName: "awd-evt-1",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if h.SSHHostPort != 0 {
		t.Fatalf("handle SSHHostPort = %d, want 0", h.SSHHostPort)
	}
	st, _ := f.Inspect(context.Background(), h)
	if st.SSHHostPort != 0 {
		t.Fatalf("state SSHHostPort = %d, want 0", st.SSHHostPort)
	}
}

func TestPublishedPortsIncludeSSH(t *testing.T) {
	ports, exposed := publishedPorts(Spec{InternalPort: 80, HostPort: 20021, SSHInternalPort: 22, SSHHostPort: 20321})
	if got := ports[nat.Port("80/tcp")][0].HostPort; got != "20021" {
		t.Fatalf("service binding = %q, want 20021", got)
	}
	if got := ports[nat.Port("22/tcp")][0].HostPort; got != "20321" {
		t.Fatalf("ssh binding = %q, want 20321", got)
	}
	if _, ok := exposed[nat.Port("80/tcp")]; !ok {
		t.Fatal("service port not exposed")
	}
	if _, ok := exposed[nat.Port("22/tcp")]; !ok {
		t.Fatal("ssh port not exposed")
	}
}

func TestPublishedPortsOmitSSHWhenDisabled(t *testing.T) {
	ports, exposed := publishedPorts(Spec{InternalPort: 80, HostPort: 20031})
	if len(ports) != 1 || len(exposed) != 1 {
		t.Fatalf("ports = %+v exposed = %+v, want only the service port", ports, exposed)
	}
	if _, ok := ports[nat.Port("22/tcp")]; ok {
		t.Fatal("SSH port published for a target without SSH")
	}
}

func TestDockerInspectReadsBothPorts(t *testing.T) {
	info := dockertypes.ContainerJSON{NetworkSettings: &dockertypes.NetworkSettings{}}
	info.NetworkSettings.Ports = nat.PortMap{
		nat.Port("80/tcp"): []nat.PortBinding{{HostPort: "20041"}},
		nat.Port("22/tcp"): []nat.PortBinding{{HostPort: "20341"}},
	}
	if got := publishedHostPort(info, 80); got != 20041 {
		t.Fatalf("service host port = %d, want 20041", got)
	}
	if got := publishedHostPort(info, 22); got != 20341 {
		t.Fatalf("ssh host port = %d, want 20341", got)
	}
	if got := publishedHostPort(info, 2222); got != 0 {
		t.Fatalf("unknown host port = %d, want 0", got)
	}
	if got := publishedHostPort(info, 0); got != 0 {
		t.Fatalf("zero internal port = %d, want 0", got)
	}
}

func TestPortPoolAllocatesKindsIndependently(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, targetID := m2SeedEventTarget(t, pool)
	gameboxID := m2SeedGamebox(t, pool, eventID, targetID, "kinds")
	p := PortPool{Start: 19440, End: 19442}

	servicePort, err := testAllocate(pool, p, eventID, gameboxID, "service")
	if err != nil {
		t.Fatalf("allocate service: %v", err)
	}
	sshPort, err := testAllocate(pool, p, eventID, gameboxID, "ssh")
	if err != nil {
		t.Fatalf("allocate ssh: %v", err)
	}
	if servicePort == sshPort {
		t.Fatalf("both kinds share port %d", servicePort)
	}
	var kinds int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(DISTINCT kind) FROM port_allocations WHERE gamebox_id=$1`, gameboxID).Scan(&kinds); err != nil {
		t.Fatalf("count kinds: %v", err)
	}
	if kinds != 2 {
		t.Fatalf("kinds = %d, want 2", kinds)
	}

	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := p.Release(ctx, tx, gameboxID); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit release: %v", err)
	}
	var left int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM port_allocations WHERE gamebox_id=$1`, gameboxID).Scan(&left); err != nil {
		t.Fatalf("count allocations: %v", err)
	}
	if left != 0 {
		t.Fatalf("allocations left after release = %d", left)
	}
}

func TestProvisionAllocatesServiceAndSSHPorts(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedSSHServiceEvent(t, pool, "ready")
	seedTeam(t, pool, eventID, "Blue", "approved")

	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19460, End: 19470})
	box := provisionOneBox(t, svc, eventID)

	spec, ok := fake.SpecFor(box.ContainerID)
	if !ok {
		t.Fatalf("fake has no spec for %s", box.ContainerID)
	}
	servicePort := valueOrZero(box.HostPort)
	if spec.HostPort != servicePort || spec.SSHHostPort == 0 || spec.SSHHostPort == servicePort {
		t.Fatalf("spec ports = %d/%d, view port %d", spec.HostPort, spec.SSHHostPort, servicePort)
	}

	var dbSSHPort int32
	if err := pool.QueryRow(context.Background(),
		`SELECT ssh_host_port FROM gameboxes WHERE id=$1`, box.ID).Scan(&dbSSHPort); err != nil {
		t.Fatalf("load ssh_host_port: %v", err)
	}
	if dbSSHPort != spec.SSHHostPort {
		t.Fatalf("db ssh port = %d, spec = %d", dbSSHPort, spec.SSHHostPort)
	}

	rows, err := pool.Query(context.Background(),
		`SELECT kind, port FROM port_allocations WHERE gamebox_id=$1 ORDER BY kind`, box.ID)
	if err != nil {
		t.Fatalf("load allocations: %v", err)
	}
	defer rows.Close()
	found := map[string]int32{}
	for rows.Next() {
		var kind string
		var port int32
		if err := rows.Scan(&kind, &port); err != nil {
			t.Fatalf("scan allocation: %v", err)
		}
		found[kind] = port
	}
	if found["service"] != servicePort || found["ssh"] != spec.SSHHostPort {
		t.Fatalf("allocations = %+v, want service=%d ssh=%d", found, servicePort, spec.SSHHostPort)
	}
}

func TestResetReallocatesBusySSHPort(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedSSHServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")

	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19480, End: 19490})
	before := provisionOneBox(t, svc, eventID)

	var oldSSHPort, servicePort int32
	if err := pool.QueryRow(context.Background(),
		`SELECT ssh_host_port FROM gameboxes WHERE id=$1`, before.ID).Scan(&oldSSHPort); err != nil {
		t.Fatalf("load ssh port: %v", err)
	}
	if err := pool.QueryRow(context.Background(),
		`SELECT port FROM port_allocations WHERE gamebox_id=$1 AND kind='service'`, before.ID).Scan(&servicePort); err != nil {
		t.Fatalf("load service allocation: %v", err)
	}

	ln, err := net.Listen("tcp", "0.0.0.0:"+strconv.Itoa(int(oldSSHPort)))
	if err != nil {
		t.Skipf("cannot occupy SSH port %d: %v", oldSSHPort, err)
	}
	defer func() { _ = ln.Close() }()

	res, err := svc.Reset(context.Background(), before.ID, nil)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if !res.SSHPortChanged || res.SSHHostPort == oldSSHPort {
		t.Fatalf("reset result = %+v, want a rotated SSH port (old %d)", res, oldSSHPort)
	}
	if res.PortChanged || res.HostPort != servicePort {
		t.Fatalf("service port changed: %+v, want %d", res, servicePort)
	}

	var serviceKind, sshKind int32
	if err := pool.QueryRow(context.Background(),
		`SELECT port FROM port_allocations WHERE gamebox_id=$1 AND kind='service'`, before.ID).Scan(&serviceKind); err != nil {
		t.Fatalf("load service allocation: %v", err)
	}
	if err := pool.QueryRow(context.Background(),
		`SELECT port FROM port_allocations WHERE gamebox_id=$1 AND kind='ssh'`, before.ID).Scan(&sshKind); err != nil {
		t.Fatalf("load ssh allocation: %v", err)
	}
	if serviceKind != servicePort || sshKind != res.SSHHostPort {
		t.Fatalf("allocations = service %d / ssh %d, want %d / %d", serviceKind, sshKind, servicePort, res.SSHHostPort)
	}
}

func TestReconcileFixesSSHPortMismatch(t *testing.T) {
	pool := storetest.NewDB(t)
	eventID, _ := seedSSHServiceEvent(t, pool, "running")
	seedTeam(t, pool, eventID, "Blue", "approved")

	fake := NewFake()
	svc := newTestService(pool, fake, PortPool{Start: 19500, End: 19510})
	box := provisionOneBox(t, svc, eventID)

	var servicePort int32
	if err := pool.QueryRow(context.Background(),
		`SELECT port FROM port_allocations WHERE gamebox_id=$1 AND kind='service'`, box.ID).Scan(&servicePort); err != nil {
		t.Fatalf("load service allocation: %v", err)
	}
	newSSHPort := int32(19509)
	if err := fake.SetSSHHostPort(box.ContainerID, newSSHPort); err != nil {
		t.Fatalf("set ssh port: %v", err)
	}

	report, err := svc.ReconcileEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("ReconcileEvent: %v", err)
	}
	var sshMismatch bool
	for _, m := range report.PortMismatches {
		if m.Kind == "ssh" && m.Actual == newSSHPort {
			sshMismatch = true
		}
	}
	if !sshMismatch {
		t.Fatalf("port mismatches = %+v, want an ssh mismatch", report.PortMismatches)
	}
	var dbSSHPort, sshAlloc, serviceAlloc int32
	if err := pool.QueryRow(context.Background(),
		`SELECT ssh_host_port FROM gameboxes WHERE id=$1`, box.ID).Scan(&dbSSHPort); err != nil {
		t.Fatalf("load ssh_host_port: %v", err)
	}
	if dbSSHPort != newSSHPort {
		t.Fatalf("db ssh port = %d, want %d", dbSSHPort, newSSHPort)
	}
	if err := pool.QueryRow(context.Background(),
		`SELECT port FROM port_allocations WHERE gamebox_id=$1 AND kind='ssh'`, box.ID).Scan(&sshAlloc); err != nil {
		t.Fatalf("load ssh allocation: %v", err)
	}
	if sshAlloc != newSSHPort {
		t.Fatalf("ssh allocation = %d, want %d", sshAlloc, newSSHPort)
	}
	if err := pool.QueryRow(context.Background(),
		`SELECT port FROM port_allocations WHERE gamebox_id=$1 AND kind='service'`, box.ID).Scan(&serviceAlloc); err != nil {
		t.Fatalf("load service allocation: %v", err)
	}
	if serviceAlloc != servicePort {
		t.Fatalf("service allocation = %d, want untouched %d", serviceAlloc, servicePort)
	}
}

func valueOrZero(v *int32) int32 {
	if v == nil {
		return 0
	}
	return *v
}
